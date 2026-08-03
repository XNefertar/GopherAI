package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"GopherAI/common/aihelper"
	"GopherAI/common/mysql"
	"GopherAI/common/rabbitmq"
	"GopherAI/common/redis"
	appconfig "GopherAI/config"
	"GopherAI/dao/message"
	"GopherAI/model"
	"GopherAI/router"
	mcpservice "GopherAI/service/mcp"
	ragservice "GopherAI/service/rag"
	routerpkg "GopherAI/service/router"
)

// shutdownTimeout 是优雅停机各阶段的总超时上限。
// 超过该时间后，即使仍有 in-flight 请求/消息也会强制退出，避免进程 hang 死。
const shutdownTimeout = 30 * time.Second

// App 负责应用的依赖装配与生命周期管理。
//
// 设计动机：
//   - 原 main.go 把「初始化顺序」「HTTP 启动」「信号处理」全部手写揉在一起，
//     既无法优雅停机，也存在 readDataFromDB 全量预热导致的启动慢/内存膨胀。
//   - App 把「装配（Init）→ 运行（Run）→ 优雅停机（Shutdown）」三段式生命周期
//     收敛为单一入口，关闭顺序与依赖顺序严格逆向对应，体现应用骨架（Bootstrap）的分层设计。
//   - 会话历史不再启动时全量预热，改为首次访问时按需惰性加载（见 AIHelper.Hydrate），
//     启动复杂度从 O(全表消息) 降为 O(1)。
type App struct {
	server *http.Server
}

// New 构造应用实例。
func New() *App {
	return &App{}
}

// Run 装配全部依赖、启动服务，并阻塞直到收到终止信号后优雅退出。
func (a *App) Run() error {
	conf := appconfig.GetConfig()
	host := conf.MainConfig.Host
	port := conf.MainConfig.Port

	// 1. 基础设施依赖装配（顺序即依赖顺序）
	if err := mysql.InitMysql(); err != nil {
		return fmt.Errorf("init mysql: %w", err)
	}
	redis.Init()
	rabbitmq.InitRabbitMQ()

	// 1.5 将持久化回调注入 AI 模型工厂，并注册所有模型类型：
	//     - 依赖反转：common/aihelper 不再直接依赖 dao/message 和 common/rabbitmq。
	//     - 模型注册外部化：工厂不再硬编码模型类型，由 app.go 统一装配。
	factory := aihelper.GetGlobalFactory()
	factory.SetPersistFuncs(
		makeSaveFunc(),
		makeHydrateFunc(),
		makeFlushFunc(),
	)
	registerModels(factory)

	// 1.6 会话缓存容量治理接线：
	//   - 把 MQ 落库成功的回灌通道接到 manager，让淘汰前的 Flush 精确判断已落库消息，避免重复写；
	//   - 启动后台空闲回收 sweeper（按 idleTimeout 淘汰长时间无访问的会话）。
	rabbitmq.OnMessagePersisted = func(userName, sessionID string) {
		aihelper.GetGlobalManager().MarkPersisted(userName, sessionID)
	}
	aihelper.GetGlobalManager().Start()

	// 1.6 注入路由器构造函数（避免 common/aihelper 直接 import service/router 造成循环依赖），
	//     并主动初始化全局混合路由器（LLM 语义分类器）。
	aihelper.SetRouterConstructor(func(ctx context.Context) aihelper.HybridRouter {
		return routerpkg.NewLLMClassifierRouter(ctx)
	})
	aihelper.InitGlobalRouter(context.Background())

	// 2. 启动 HTTP 服务（在 goroutine 中运行，便于主协程阻塞等待信号）
	//    注：会话历史不再全量预热，改为首次访问时按需惰性加载（见 AIHelper.Hydrate）
	r := router.InitRouter()
	a.server = &http.Server{
		Addr:    fmt.Sprintf("%s:%d", host, port),
		Handler: r,
	}
	go func() {
		log.Printf("[app] http server listening on %s", a.server.Addr)
		if err := a.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[app] http server fatal: %v", err)
		}
	}()

	// 4. 阻塞等待终止信号
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Println("[app] received shutdown signal, draining...")

	// 5. 优雅停机
	return a.Shutdown()
}

// Shutdown 按依赖逆序释放资源：先停止接入新请求，再排空 MQ 消费，最后回收连接。
func (a *App) Shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	// ① 停止接入：拒绝新请求，等待 in-flight 请求完成
	if a.server != nil {
		log.Println("[app] shutting down http server (waiting for in-flight requests)...")
		if err := a.server.Shutdown(ctx); err != nil {
			log.Printf("[app] http shutdown error: %v", err)
		}
	}

	// ② 排空消费：停止投递新消息，等待 in-flight 消息落库完成
	log.Println("[app] shutting down rabbitmq consumer...")
	rabbitmq.ShutdownRabbitMQ(ctx)

	// ②.5 落库兜底：先停 sweeper，再把内存中尚未被 MQ 消费者写回 DB 的消息直接 Flush，
	//      避免停机丢上下文（已脱离 map 的会话由 sweeper 自行 Flush，不会重复写）。
	aihelper.GetGlobalManager().Stop()
	aihelper.GetGlobalManager().FlushAll(ctx)

	// ③ 释放连接：Redis → MySQL
	log.Println("[app] closing redis...")
	if err := redis.Close(); err != nil {
		log.Printf("[app] redis close error: %v", err)
	}
	log.Println("[app] closing mysql...")
	if err := mysql.Close(); err != nil {
		log.Printf("[app] mysql close error: %v", err)
	}

	log.Println("[app] shutdown complete")
	return nil
}

// —— 模型注册 ——
// 将原来硬编码在工厂内部的模型注册收敛到 app 装配层，实现依赖外部化。

func registerModels(factory *aihelper.AIModelFactory) {
	// OpenAI/兼容接口聊天模型
	factory.RegisterModel(aihelper.ModelTypeOpenAI, func(ctx context.Context, opts aihelper.CreateOptions) (aihelper.AIModel, error) {
		return aihelper.NewOpenAIModel(ctx, opts)
	})
	// RAG 检索增强生成模型（实现位于 service/rag）
	factory.RegisterModel(aihelper.ModelTypeRAG, func(ctx context.Context, opts aihelper.CreateOptions) (aihelper.AIModel, error) {
		ragOpts, ok := opts.(aihelper.RAGOptions)
		if !ok {
			return nil, fmt.Errorf("RAG model expected RAGOptions")
		}
		return ragservice.NewRAGModel(ctx, ragOpts.Username, ragOpts.KbID())
	})
	// MCP 工具调用模型（实现位于 service/mcp）
	factory.RegisterModel(aihelper.ModelTypeMCP, func(ctx context.Context, opts aihelper.CreateOptions) (aihelper.AIModel, error) {
		mcpOpts, ok := opts.(aihelper.MCPOptions)
		if !ok {
			return nil, fmt.Errorf("MCP model expected MCPOptions")
		}
		return mcpservice.NewMCPModel(ctx, mcpOpts.Username)
	})
	// Ollama 本地模型
	factory.RegisterModel(aihelper.ModelTypeOllama, func(ctx context.Context, opts aihelper.CreateOptions) (aihelper.AIModel, error) {
		ollamaOpts, ok := opts.(aihelper.OllamaOptions)
		if !ok {
			return nil, fmt.Errorf("Ollama model expected OllamaOptions")
		}
		if ollamaOpts.BaseURL == "" || ollamaOpts.ModelName == "" {
			return nil, fmt.Errorf("Ollama model requires BaseURL and ModelName")
		}
		return aihelper.NewOllamaModel(ctx, ollamaOpts.BaseURL, ollamaOpts.ModelName)
	})
}

// —— 持久化回调工厂函数 ——
// 以下三个函数将原本硬编码在 common/aihelper 中的持久化逻辑（RabbitMQ 发布、DB 读写）
// 收敛到 app 装配层，作为回调注入到工厂，实现依赖反转。

// makeSaveFunc 构造消息异步落库回调（通过 RabbitMQ 发布）。
func makeSaveFunc() aihelper.PersistFunc {
	return func(msg *model.Message) (*model.Message, error) {
		data := rabbitmq.GenerateMessageMQParam(msg.SessionID, msg.Content, msg.UserName, msg.IsUser)
		if err := rabbitmq.RMQMessage.Publish(data); err != nil {
			return msg, err
		}
		return msg, nil
	}
}

// makeHydrateFunc 构造会话历史惰性加载回调（从 MySQL 按 sessionID 查询）。
func makeHydrateFunc() aihelper.HydrateFunc {
	return func(ctx context.Context, sessionID string) ([]model.Message, error) {
		return message.GetMessagesBySessionID(ctx, sessionID)
	}
}

// makeFlushFunc 构造批量消息兜底落库回调（直接写 MySQL，不经过 MQ）。
// 用于淘汰/停机场景下把内存中尚未被 MQ 消费者写入的消息直接持久化。
//
// 容错策略：逐条写入，单条失败不中断整批，确保每条消息都有机会落库。
// 全部尝试完毕后再汇总所有错误返回，避免因中间某条失败导致后续消息被永久跳过。
func makeFlushFunc() aihelper.FlushFunc {
	return func(ctx context.Context, messages []*model.Message) error {
		var errs []error
		for i, m := range messages {
			if m.CreatedAt.IsZero() {
				m.CreatedAt = time.Now()
			}
			if _, err := message.CreateMessage(ctx, m); err != nil {
				errs = append(errs, fmt.Errorf("message[%d/%d] session=%s: %w", i+1, len(messages), m.SessionID, err))
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("flush %d/%d messages failed: %v", len(errs), len(messages), errs)
		}
		return nil
	}
}
