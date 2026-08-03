package aihelper

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"GopherAI/model"
	"GopherAI/utils"
)

// —— 持久化策略回调类型 ——
// 通过依赖反转将消息落库的具体实现（RabbitMQ / MySQL）从 common/aihelper 剥离到上层注入。

// PersistFunc 单条消息持久化回调（替代原有的 saveFunc）。
// 传入消息、传出持久化后的消息（可能包含 DB 自增 ID 等）。
type PersistFunc func(msg *model.Message) (*model.Message, error)

// HydrateFunc 从持久化存储按会话 ID 加载历史消息。
type HydrateFunc func(ctx context.Context, sessionID string) ([]model.Message, error)

// FlushFunc 批量将未落库的消息直接写入持久化存储。
type FlushFunc func(ctx context.Context, messages []*model.Message) error

// AIHelper AI助手结构体，包含消息历史和AI模型
type AIHelper struct {
	model    AIModel
	messages []*model.Message
	mu       sync.RWMutex
	//一个会话绑定一个AIHelper
	SessionID   string
	UserName    string // 所属用户，供 LRU 淘汰时从 manager 两级 map 摘离
	saveFunc    PersistFunc
	hydrateFunc HydrateFunc // 惰性加载回调，替代直接依赖 dao/message
	flushFunc   FlushFunc   // 批量落库回调，替代直接依赖 dao/message
	hydrated    bool         // 标记历史是否已从 DB 惰性加载，避免重复加载

	// —— 以下字段为 Phase 2 容量治理引入 ——
	lastAccess int64         // 最近访问时间（unix nano，原子读写），用于空闲 TTL 回收
	persisted  []bool        // 与 messages 一一对应：true=已落库；淘汰前 Flush 仅写 false 项，避免与 MQ 重复落库
	lruElem    *list.Element // 在 AIHelperManager.lru 中的占位，用于 O(1) LRU 移动/淘汰
}

// NewAIHelper 创建新的AIHelper实例。
// 三个持久化回调由上层（app.go）注入，common/aihelper 不再直接依赖 rabbitmq 和 dao/message。
func NewAIHelper(aiModel AIModel, sessionID string, saveFunc PersistFunc, hydrateFunc HydrateFunc, flushFunc FlushFunc) *AIHelper {
	return &AIHelper{
		model:       aiModel,
		messages:    make([]*model.Message, 0),
		persisted:   make([]bool, 0),
		saveFunc:    saveFunc,
		hydrateFunc: hydrateFunc,
		flushFunc:   flushFunc,
		SessionID:   sessionID,
	}
}

// addMessage 添加消息到内存中并调用自定义存储函数
func (a *AIHelper) AddMessage(Content string, UserName string, IsUser bool, Save bool) {
	a.Touch() // 活跃写入即刷新空闲计时，避免被 TTL 误回收
	userMsg := model.Message{
		SessionID: a.SessionID,
		Content:   Content,
		UserName:  UserName,
		IsUser:    IsUser,
	}
	a.mu.Lock()
	a.messages = append(a.messages, &userMsg)
	a.persisted = append(a.persisted, false) // 新消息尚未落库
	a.mu.Unlock()
	if Save {
		a.saveFunc(&userMsg)
	}
}

// SaveMessage 保存消息到数据库（通过回调函数避免循环依赖）
// 通过传入func，自己调用外部的保存函数，即可支持同步异步等多种策略
func (a *AIHelper) SetSaveFunc(saveFunc func(*model.Message) (*model.Message, error)) {
	a.saveFunc = saveFunc
}

// GetMessages 获取所有消息历史
func (a *AIHelper) GetMessages() []*model.Message {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*model.Message, len(a.messages))
	copy(out, a.messages)
	return out
}

// 同步生成
func (a *AIHelper) GenerateResponse(ctx context.Context, userName string, userQuestion string) (*model.Message, error) {

	//调用存储函数
	a.AddMessage(userQuestion, userName, true, true)

	a.mu.RLock()
	//将model.Message转化成schema.Message
	messages := utils.ConvertToSchemaMessages(a.messages)
	currentModel := a.model
	a.mu.RUnlock()

	//调用模型生成回复
	schemaMsg, err := currentModel.GenerateResponse(ctx, messages)
	if err != nil {
		return nil, err
	}

	//将schema.Message转化成model.Message
	modelMsg := utils.ConvertToModelMessage(a.SessionID, userName, schemaMsg)

	//调用存储函数
	a.AddMessage(modelMsg.Content, userName, false, true)

	return modelMsg, nil
}

// 流式生成
func (a *AIHelper) StreamResponse(ctx context.Context, userName string, cb StreamCallback, userQuestion string) (*model.Message, error) {

	//调用存储函数
	a.AddMessage(userQuestion, userName, true, true)

	a.mu.RLock()
	messages := utils.ConvertToSchemaMessages(a.messages)
	currentModel := a.model
	a.mu.RUnlock()

	content, err := currentModel.StreamResponse(ctx, messages, cb)
	if err != nil {
		return nil, err
	}
	//转化成model.Message
	modelMsg := &model.Message{
		SessionID: a.SessionID,
		UserName:  userName,
		Content:   content,
		IsUser:    false,
	}

	//调用存储函数
	a.AddMessage(modelMsg.Content, userName, false, true)

	return modelMsg, nil
}

// GetModelType 获取模型类型
func (a *AIHelper) GetModelType() string {
	return a.model.GetModelType()
}

func (a *AIHelper) SwitchModel(newModel AIModel) {
	a.mu.Lock()
	a.model = newModel
	a.mu.Unlock()
}

// Hydrate 惰性从 DB 加载会话历史到内存。
//
// 设计要点：
//   - 仅放入内存、不回写 MQ（直接 append 而非 AddMessage），避免历史消息被重复发布到消息队列落库。
//   - 使用 hydrated 标记 + double-check，保证并发下只加载一次。
//   - 本方法在 AIHelperManager 的锁之外调用，因此只操作本 helper 自身的 mu，不持有 manager 锁，
//     避免 DB 查询阻塞其他会话的并发创建。
//   - 实际加载逻辑由 hydrateFunc 回调执行，由上层注入（app.go），common/aihelper 不直接依赖 dao/message。
func (a *AIHelper) Hydrate(ctx context.Context) error {
	a.mu.Lock()
	if a.hydrated {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	if a.hydrateFunc == nil {
		return fmt.Errorf("hydrateFunc not set for session=%s", a.SessionID)
	}
	msgs, err := a.hydrateFunc(ctx, a.SessionID)
	if err != nil {
		return err
	}

	a.mu.Lock()
	if a.hydrated { // double-check，防止并发重复加载
		a.mu.Unlock()
		return nil
	}
	for i := range msgs {
		m := &msgs[i]
		a.messages = append(a.messages, m)
		a.persisted = append(a.persisted, true) // 从 DB 加载的历史视为已落库
	}
	a.hydrated = true
	a.mu.Unlock()
	return nil
}

// Touch 刷新最近访问时间（原子写），供 LRU 与空闲 TTL 判断使用。
func (a *AIHelper) Touch() {
	atomic.StoreInt64(&a.lastAccess, time.Now().UnixNano())
}

// idleFor 返回自最近访问以来经过的时长。
func (a *AIHelper) idleFor(now time.Time) time.Duration {
	return now.Sub(time.Unix(0, atomic.LoadInt64(&a.lastAccess)))
}

// Flush 将内存中尚未落库的消息（persisted=false）直接写回 DB。
//
// 设计要点：
//   - 仅在淘汰/停机兜底时调用，作为 MQ 异步落库的安全网，确保上下文不丢。
//   - 只写 persisted=false 的项，且写前即标记为 true，避免与 MQ 消费者重复落库。
//   - 在 manager 中于锁外调用，避免持锁写 DB 阻塞其他会话。
//   - 实际写库逻辑由 flushFunc 回调执行，由上层注入（app.go），common/aihelper 不直接依赖 dao/message。
//   - 若 flushFunc 返回错误，回退整批 persisted 标记，确保下次 Flush 或 MQ 消费者可重试写入。
func (a *AIHelper) Flush(ctx context.Context) error {
	a.mu.Lock()
	var batch []*model.Message
	var indices []int // 记录被标记为 persisted 的消息索引，失败时回退
	for i := range a.messages {
		if !a.persisted[i] {
			batch = append(batch, a.messages[i])
			indices = append(indices, i)
			a.persisted[i] = true
		}
	}
	a.mu.Unlock()

	if len(batch) == 0 {
		return nil
	}
	if a.flushFunc == nil {
		return fmt.Errorf("flushFunc not set for session=%s", a.SessionID)
	}
	if err := a.flushFunc(ctx, batch); err != nil {
		// 写库失败，回退 persisted 标记，下次 Flush 或 MQ 消费者重试。
		// 注意：已通过 MQ 落库的消息会被 MarkPersisted 重新标记为 true，
		// 所以短暂回退不会导致已落库消息被 MQ 消费者重复写入。
		a.mu.Lock()
		for _, idx := range indices {
			a.persisted[idx] = false
		}
		a.mu.Unlock()
		return fmt.Errorf("flush session=%s: %w", a.SessionID, err)
	}
	return nil
}

// MarkPersisted 由 MQ 消费者落库成功后回灌：将最早一条未落库消息标记为已落库。
// 依赖 MQ 单会话 FIFO 顺序，保证与内存追加顺序一致。
func (a *AIHelper) MarkPersisted() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.persisted {
		if !a.persisted[i] {
			a.persisted[i] = true
			return
		}
	}
}
