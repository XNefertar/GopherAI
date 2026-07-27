package aihelper

import (
	"context"
	"fmt"
	"sync"
)

// ModelCreator 定义模型创建函数类型（需要 context）
type ModelCreator func(ctx context.Context, opts CreateOptions) (AIModel, error)

// AIModelFactory AI模型工厂
type AIModelFactory struct {
	creators    map[string]ModelCreator
	saveFunc    PersistFunc // 单条消息落库回调，由上层注入
	hydrateFunc HydrateFunc // 会话历史加载回调，由上层注入
	flushFunc   FlushFunc   // 批量消息落库回调，由上层注入
}

var (
	globalFactory *AIModelFactory
	factoryOnce   sync.Once
)

// GetGlobalFactory 获取全局单例。
// 模型注册由上层 app.go 通过 RegisterModel 完成，不在工厂内部硬编码。
func GetGlobalFactory() *AIModelFactory {
	factoryOnce.Do(func() {
		globalFactory = &AIModelFactory{
			creators: make(map[string]ModelCreator),
		}
	})
	return globalFactory
}

// CreateAIModel 根据类型创建 AI 模型
func (f *AIModelFactory) CreateAIModel(ctx context.Context, opts CreateOptions) (AIModel, error) {
	if opts == nil {
		return nil, fmt.Errorf("create options is nil")
	}
	modelType := opts.ModelType()
	creator, ok := f.creators[modelType]
	if !ok {
		return nil, fmt.Errorf("unsupported model type: %s", modelType)
	}
	return creator(ctx, opts)
}

// CreateAIHelper 一键创建 AIHelper，持久化回调从工厂注入。
func (f *AIModelFactory) CreateAIHelper(ctx context.Context, sessionID string, opts CreateOptions) (*AIHelper, error) {
	model, err := f.CreateAIModel(ctx, opts)
	if err != nil {
		return nil, err
	}
	return NewAIHelper(model, sessionID, f.saveFunc, f.hydrateFunc, f.flushFunc), nil
}

// SetPersistFuncs 设置持久化回调（由上层 app.go 在启动时注入）。
// 应在 GetGlobalFactory 之后、任何 CreateAIHelper 调用之前执行。
func (f *AIModelFactory) SetPersistFuncs(save PersistFunc, hydrate HydrateFunc, flush FlushFunc) {
	f.saveFunc = save
	f.hydrateFunc = hydrate
	f.flushFunc = flush
}

// RegisterModel 可扩展注册
func (f *AIModelFactory) RegisterModel(modelType string, creator ModelCreator) {
	f.creators[modelType] = creator
}
