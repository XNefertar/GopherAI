# common/aihelper 包解耦重构设计方案

## 1. 背景与动机

当前 `common/aihelper` 包跨越多层边界，同时依赖 `dao/message`、`common/rabbitmq`、`common/rag`、`model`、`utils` 等重型基础设施包。这违反了"common 包应该是轻量基础设施"的原则，导致：

- 任何一个使用 `AIHelper` 的调用方都间接依赖 rabbitmq/dao 等重型包
- 单测需要 mock 多层外部依赖
- 路由决策逻辑（业务行为）和模型工厂（基础设施）混在一起

### 当前依赖关系（问题所在）

```
common/aihelper/aihelper.go
  ├── import "GopherAI/common/rabbitmq"    ← 直接调用 RabbitMQ
  ├── import "GopherAI/dao/message"         ← 直接读写 MySQL
  ├── import "GopherAI/model"               ← 直接依赖数据模型
  └── import "GopherAI/utils"               ← 直接依赖工具函数

common/aihelper/model.go  (RAGModel/MCPModel)
  └── import "GopherAI/common/rag"          ← 直接做检索编排

common/aihelper/router.go + router_llm.go
  └── import "GopherAI/dao/session"         ← 路由决策依赖 DB 查询
```

---

## 2. 总体策略：依赖反转 + 渐进迁移

核心原则：**接口定义留在 `common/aihelper`，实现注入在上层（`app.go`）**。

分两步走，每步独立可交付、可回滚：

| 阶段 | 范围 | 目标 | 风险 |
|------|------|------|------|
| **Phase 1** | `aihelper.go` 持久化解耦 | 消除对 `rabbitmq`、`dao/message`、`utils` 的直接依赖 | 低（只改注入方式） |
| **Phase 2** | 路由 + 模型实现上移 | 路由和 RAG/MCP 模型实现移到 service 层 | 中（包拆分） |

---

## 3. Phase 1：AIHelper 持久化解耦

### 3.1 目标

将 `AIHelper` 中三条持久化路径全部改为外部注入回调：

| 当前直接依赖 | 改造方式 |
|-------------|---------|
| `NewAIHelper` 硬编码 `saveFunc = rabbitmq.Publish` | `saveFunc` 改为构造参数注入 |
| `Hydrate()` 直接调 `message.GetMessagesBySessionID` | 新增 `hydrateFunc` 回调注入 |
| `Flush()` 直接调 `message.CreateMessage` | 新增 `flushFunc` 回调注入 |
| `GenerateResponse/StreamResponse` 中调 `utils.ConvertToSchemaMessages` | 改为 `AIHelper` 自身持有转换函数 |

### 3.2 接口定义

在 `common/aihelper/aihelper.go` 中新增持久化策略接口与回调类型：

```go
// PersistFunc 单条消息持久化回调（用于 saveFunc）。
// 传入消息、传出持久化后的消息（可能包含 DB 自增 ID 等）。
type PersistFunc func(msg *model.Message) (*model.Message, error)

// HydrateFunc 从持久化存储加载会话历史。
type HydrateFunc func(ctx context.Context, sessionID string) ([]*model.Message, error)

// FlushFunc 批量将未落库的消息直接写入持久化存储。
type FlushFunc func(ctx context.Context, messages []*model.Message) error
```

> 注意：虽然 `PersistFunc`、`HydrateFunc`、`FlushFunc` 参数类型中包含 `*model.Message`，这仍然是 `common/aihelper` 对 `model` 包的依赖。但 `model.Message` 是纯数据结构（零内部依赖），这个依赖是**可接受的**——类似于 `common/mysql` 也依赖 `model`。真正的"重"依赖是 `dao/message` 和 `common/rabbitmq` 这种带有外部 IO 的包。

### 3.3 AIHelper 结构体改造

```go
// 改造前
type AIHelper struct {
    model    AIModel
    messages []*model.Message
    saveFunc func(*model.Message) (*model.Message, error)
    // ... 其他字段
}

func NewAIHelper(aiModel AIModel, SessionID string) *AIHelper {
    return &AIHelper{
        saveFunc: func(msg *model.Message) (*model.Message, error) {
            data := rabbitmq.GenerateMessageMQParam(...)
            err := rabbitmq.RMQMessage.Publish(data)
            return msg, err
        },
        // ... 其他字段
    }
}

// 改造后
type AIHelper struct {
    model       AIModel
    messages    []*model.Message
    saveFunc    PersistFunc   // 改为新类型
    hydrateFunc HydrateFunc   // 新增
    flushFunc   FlushFunc     // 新增
    // ... 其他字段不变
}
```

### 3.4 构造函数改造

```go
// 改造前
func NewAIHelper(aiModel AIModel, SessionID string) *AIHelper { ... }

// 改造后
// NewAIHelper 创建 AIHelper，持久化策略通过回调注入。
// 调用方（app.go 或上层 facade）负责提供 saveFunc、hydrateFunc、flushFunc 的具体实现。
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
```

### 3.5 Hydrate 和 Flush 方法改造

```go
// 改造前：直接调 dao/message
func (a *AIHelper) Hydrate(ctx context.Context) error {
    // ...
    msgs, err := message.GetMessagesBySessionID(ctx, a.SessionID)  // ← 直接依赖 dao
    // ...
}

// 改造后：通过注入的回调
func (a *AIHelper) Hydrate(ctx context.Context) error {
    a.mu.Lock()
    if a.hydrated {
        a.mu.Unlock()
        return nil
    }
    a.mu.Unlock()

    if a.hydrateFunc == nil {
        return fmt.Errorf("hydrateFunc not set")
    }
    msgs, err := a.hydrateFunc(ctx, a.SessionID)
    // ... 其余逻辑不变
}
```

```go
// 改造前：直接调 dao/message
func (a *AIHelper) Flush(ctx context.Context) error {
    // ...
    for _, m := range batch {
        if _, err := message.CreateMessage(ctx, m); err != nil {  // ← 直接依赖 dao
            // ...
        }
    }
    // ...
}

// 改造后：通过注入的回调
func (a *AIHelper) Flush(ctx context.Context) error {
    // ... 收集 batch 逻辑不变 ...

    if a.flushFunc == nil {
        return fmt.Errorf("flushFunc not set")
    }
    return a.flushFunc(ctx, batch)
}
```

### 3.6 注入点：app.go

所有回调实现收敛在 `app/app.go`，这是唯一的装配点：

```go
// app/app.go 新增持久化回调工厂

func makeSaveFunc() aihelper.PersistFunc {
    return func(msg *model.Message) (*model.Message, error) {
        data := rabbitmq.GenerateMessageMQParam(msg.SessionID, msg.Content, msg.UserName, msg.IsUser)
        if err := rabbitmq.RMQMessage.Publish(data); err != nil {
            return msg, err
        }
        return msg, nil
    }
}

func makeHydrateFunc() aihelper.HydrateFunc {
    return func(ctx context.Context, sessionID string) ([]*model.Message, error) {
        msgs, err := message.GetMessagesBySessionID(ctx, sessionID)
        if err != nil {
            return nil, err
        }
        result := make([]*model.Message, len(msgs))
        for i := range msgs {
            result[i] = &msgs[i]
        }
        return result, nil
    }
}

func makeFlushFunc() aihelper.FlushFunc {
    return func(ctx context.Context, messages []*model.Message) error {
        for _, m := range messages {
            if m.CreatedAt.IsZero() {
                m.CreatedAt = time.Now()
            }
            if _, err := message.CreateMessage(ctx, m); err != nil {
                return err
            }
        }
        return nil
    }
}
```

然后在 `app.Run()` 中注入到工厂或全局上下文：

```go
func (a *App) Run() error {
    // ... 基础设施初始化 ...

    // 注册持久化回调到全局工厂（或通过其他方式传递给 CreateAIHelper）
    aihelper.SetDefaultPersistFuncs(
        makeSaveFunc(),
        makeHydrateFunc(),
        makeFlushFunc(),
    )

    // ... 其余不变 ...
}
```

### 3.7 影响范围

| 文件 | 改动 |
|------|------|
| `common/aihelper/aihelper.go` | `AIHelper` 结构体 + `NewAIHelper` + `Hydrate` + `Flush` |
| `common/aihelper/manager.go` | 无需改动（`NewAIHelper` 签名变了，但 manager 不直接调 `NewAIHelper`，走的是 `factory.CreateAIHelper`） |
| `common/aihelper/factory.go` | `CreateAIHelper` 改为传递持久化回调 |
| `common/aihelper/options.go` | 无需改动 |
| `common/aihelper/model.go` | 无需改动 |
| `app/app.go` | 新增 `makeSaveFunc`/`makeHydrateFunc`/`makeFlushFunc`，在 `Run()` 中注入 |
| `service/session/session.go` | **无需改动**（调的是 `manager.GetOrCreateAIHelper`，不感知内部构造） |
| `controller/` | 无需改动 |

### 3.8 Phase 1 完成后 common/aihelper 的 import

```go
// 改造前
import (
    "GopherAI/common/rabbitmq"  // ← 消除
    "GopherAI/dao/message"       // ← 消除
    "GopherAI/model"             // 保留（纯数据结构，可接受）
    "GopherAI/utils"             // ← 消除
)

// 改造后
import (
    "GopherAI/model"  // 仅保留纯数据结构依赖
)
```

---

## 4. Phase 2：路由与模型实现上移

### 4.1 目标

将业务决策逻辑（路由）和业务编排（RAG/MCP 模型）从 `common/aihelper` 移到 `service/` 下。

### 4.2 新包结构

```
common/aihelper/                    ← 轻量基础设施（仅依赖 config + model）
├── options.go                     不变
├── factory.go                     不变（去掉 registerCreators 硬编码，改为纯注册）
├── catalog.go                     不变
├── model_interface.go             从 model.go 抽出 AIModel 接口 + StreamCallback
├── openai_model.go                从 model.go 抽出 OpenAIModel
├── ollama_model.go                从 model.go 抽出 OllamaModel
├── aihelper.go                    改造后的 AIHelper（持久化依赖已消除）
└── manager.go                     不变

service/router/                     ← 新增：语义路由业务决策
├── rule_router.go                 从 common/aihelper/router.go 移入
├── embedding_matcher.go           从 common/aihelper/router_embedding.go 移入
└── llm_classifier.go              从 common/aihelper/router_llm.go 移入

service/rag/                        ← 新增：RAG 业务编排
└── rag_model.go                   从 common/aihelper/model.go 中 RAGModel 移入

service/mcp/                        ← 新增：MCP 业务编排
└── mcp_model.go                   从 common/aihelper/model.go 中 MCPModel 移入

service/chat/                       ← 新增：会话聊天门面（可选）
└── facade.go                      统一入口，聚合 manager + router + rag/mcp model
```

### 4.3 关键接口保持兼容

为确保 Phase 2 对调用方透明，保留以下公开符号在 `common/aihelper` 中（通过类型别名或重新导出）：

```go
// common/aihelper/exports.go（新增，向后兼容）
package aihelper

import "GopherAI/service/router"

// 以下类型别名保证现有 import 路径不报错
type HybridRouter = router.HybridRouter
type RouteDecision = router.RouteDecision
type IntentLabel = router.IntentLabel
// ... 等
```

> 或者更简单的做法：维持 `HybridRouter` 接口定义在 `common/aihelper/router.go`，`service/router` 中的实现仍然实现该接口，全局单例的 `GetGlobalRouter` 也保留在 `common/aihelper`。这样可以做到调用方零改动（只改 import 路径在内部文件中）。

### 4.4 模型注册解耦

当前 `factory.go` 的 `registerCreators` 硬编码了四种模型注册。Phase 2 后改为**外部主动注册**：

```go
// app/app.go - 在 Run() 中注册所有模型
func registerModels() {
    factory := aihelper.GetGlobalFactory()

    // OpenAI
    factory.RegisterModel(aihelper.ModelTypeOpenAI, aihelper.NewOpenAIModel)

    // Ollama
    factory.RegisterModel(aihelper.ModelTypeOllama, aihelper.NewOllamaModel)

    // RAG（实现在 service/rag）
    factory.RegisterModel(aihelper.ModelTypeRAG, ragmodel.NewRAGModel)

    // MCP（实现在 service/mcp）
    factory.RegisterModel(aihelper.ModelTypeMCP, mcpmodel.NewMCPModel)
}
```

### 4.5 影响范围

| 文件 | 改动 |
|------|------|
| `common/aihelper/model.go` | 拆出 AIModel 接口到 `model_interface.go`，RAGModel 移到 `service/rag/`，MCPModel 移到 `service/mcp/` |
| `common/aihelper/factory.go` | 删除 `registerCreators()`，改为仅暴露 `RegisterModel` |
| `common/aihelper/router.go/router_embedding.go/router_llm.go` | 移动文件到 `service/router/`，修改 package 名，保留接口向后兼容 |
| `service/router/` | 新包，依赖 `common/aihelper`（AIModel 接口）+ `dao/session` |
| `service/rag/` | 新包，依赖 `common/aihelper`（AIModel 接口）+ `common/rag` |
| `service/mcp/` | 新包，依赖 `common/aihelper`（AIModel 接口） |
| `app/app.go` | 新增 `registerModels()` |
| `service/session/session.go` | **无需改动**（仍然走 `aihelper.GetGlobalManager().GetOrCreateAIHelper`） |

---

## 5. 迁移后测试验证

### 5.1 编译期验证（自动化）

**Phase 1 完成后需验证：**

```bash
# 1. 确认 common/aihelper 不再 import 禁用的包
grep -r "common/rabbitmq\|dao/message\|utils" common/aihelper/*.go && echo "FAIL: unwanted imports found" || echo "PASS"

# 2. 全量编译检查（所有包无 broken import）
go build ./...

# 3. 额外检查：确认 model.Message 类型的 import 仍然存在（这是允许的）
grep -r '"GopherAI/model"' common/aihelper/aihelper.go && echo "PASS: model import retained" || echo "WARN"
```

**Phase 2 完成后需验证：**

```bash
# 1. router 文件不再在 common/aihelper 下
test ! -f common/aihelper/router.go && test ! -f common/aihelper/router_llm.go && test ! -f common/aihelper/router_embedding.go && echo "PASS" || echo "FAIL"

# 2. RAG/MCP 模型构造器不再在 common/aihelper 下
grep "NewRagModel\|NewMCPModel" common/aihelper/*.go && echo "FAIL" || echo "PASS"

# 3. 新包编译通过
go build ./service/router/...
go build ./service/rag/...
go build ./service/mcp/...

# 4. 全量编译
go build ./...
```

### 5.2 单元测试

#### Phase 1 单测

```go
// common/aihelper/aihelper_persist_test.go
func TestAIHelperWithInjectedPersist(t *testing.T) {
    var savedMessages []*model.Message
    var hydratedMessages []*model.Message
    var flushedMessages []*model.Message

    saveFunc := func(msg *model.Message) (*model.Message, error) {
        savedMessages = append(savedMessages, msg)
        return msg, nil
    }
    hydrateFunc := func(ctx context.Context, sessionID string) ([]*model.Message, error) {
        return hydratedMessages, nil
    }
    flushFunc := func(ctx context.Context, msgs []*model.Message) error {
        flushedMessages = append(flushedMessages, msgs...)
        return nil
    }

    helper := NewAIHelper(
        &mockModel{modelType: ModelTypeOpenAI},
        "test-session",
        saveFunc, hydrateFunc, flushFunc,
    )

    // 测试 Hydrate
    hydratedMessages = []*model.Message{{Content: "historical", SessionID: "test-session"}}
    err := helper.Hydrate(context.Background())
    assert.NoError(t, err)
    msgs := helper.GetMessages()
    assert.Len(t, msgs, 1)
    assert.Equal(t, "historical", msgs[0].Content)

    // 测试 AddMessage + Flush
    helper.AddMessage("hello", "user1", true, false) // Save=false，不触发 saveFunc
    err = helper.Flush(context.Background())
    assert.NoError(t, err)
    assert.Len(t, flushedMessages, 1) // 只有 AddMessage 的未落库消息
    assert.Equal(t, "hello", flushedMessages[0].Content)
}

// 测试 saveFunc 为 nil 的降级行为
func TestAIHelperNilSaveFunc(t *testing.T) {
    helper := NewAIHelper(&mockModel{}, "s1", nil, nil, nil)
    // AddMessage with Save=true 且 saveFunc=nil 应不 panic
    helper.AddMessage("test", "u1", true, true)
}
```

#### Phase 2 单测要点

- `service/router/` 各文件的测试可以从 `common/aihelper/router_batch_eval_test.go` 迁移
- `service/rag/` 需要 mock `common/rag` 的 Embedding/检索接口
- `service/mcp/` 需要 mock MCP Server 响应

### 5.3 集成 / 端到端验证

```bash
# 1. 启动完整服务，确认无 panic
go run main.go

# 2. 发一个真实聊天请求，确认正常响应
curl -X POST http://localhost:9090/api/v1/AI/chat/send \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"session_id":"test-1","question":"你好","model_type":"1"}'

# 3. 测试 auto 路由
curl -X POST http://localhost:9090/api/v1/AI/chat/send \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"session_id":"test-2","question":"帮我分析这段代码的性能瓶颈","model_type":"auto"}'

# 4. 确认 Router Stats 端点正常
curl http://localhost:9090/debug/router/stats

# 5. 触发优雅停机，确认 FlushAll 兜底生效
kill -SIGTERM $(pgrep GopherAI)
# 观察日志中 [aihelper] flushall 输出

# 6. 重启后确认会话历史可从 DB 惰性恢复
# 用之前的 session_id 发消息，确认上下文连续
```

### 5.4 回归检查清单

| 检查项 | Phase 1 | Phase 2 |
|--------|---------|---------|
| 用户注册/登录 | - | - |
| 普通聊天（modelType=1） | ◆ | ◆ |
| 流式聊天（SSE） | ◆ | ◆ |
| 自动路由（modelType=auto） | ◆ | ◆ |
| RAG 检索增强 | - | ◆ |
| MCP 工具调用 | - | ◆ |
| 图像识别 | - | - |
| TTS 语音合成 | - | - |
| 会话历史惰性恢复 | ◆ | ◆ |
| LRU 淘汰 → Flush | ◆ | ◆ |
| 空闲 TTL 回收 | ◆ | ◆ |
| 优雅停机 → FlushAll | ◆ | ◆ |
| `/debug/router/stats` | ◆ | ◆ |

图例：◆ 需验证，- 不受影响

---

## 6. 风险与回滚策略

### 6.1 风险

| 风险 | 影响 | 缓解措施 |
|------|------|---------|
| `NewAIHelper` 签名变更导致 factory 中调用编译失败 | 编译期 | Phase 1 改动集中在 3-4 个文件，grep 所有 `NewAIHelper` 调用点 |
| `Hydrate`/`Flush` 回调未注入导致运行时 nil panic | 运行时 | 在 `app.go` 注入点用 `init()` 或 `Run()` 开始时 assert 回调非 nil |
| Phase 2 文件移动导致 git blame 断裂 | 可维护性 | 用 `git mv` 移动文件保留历史 |
| service/ 下新包循环依赖 | 编译期 | 严格遵循 `service/* → common/aihelper` 单向依赖 |

### 6.2 回滚方案

- **Phase 1 回滚**：恢复 `aihelper.go` 中直接 import `dao/message` 和 `common/rabbitmq` 的版本，撤销 `NewAIHelper` 签名变更。改动集中在一个文件，回滚成本极低。
- **Phase 2 回滚**：用 `git mv` 将文件移回 `common/aihelper/`，恢复 `factory.go` 中的 `registerCreators`。也可以用 `git revert` 一个 commit 完成。

---

## 7. 预计工时

| 阶段 | 工作项 | 预估 |
|------|--------|------|
| Phase 1 | `aihelper.go` 重构 + `app.go` 注入 + 单测 | 2-3h |
| Phase 2 | 包拆分（router + rag/mcp model）+ 注册解耦 + 单测迁移 | 4-6h |
