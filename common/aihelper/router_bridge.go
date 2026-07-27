package aihelper

import (
	"context"
	"sync"
)

// RouteDecision 表示一次路由决策的结果，便于上层埋点与排障。
type RouteDecision struct {
	// ModelType 最终选择的模型类型（ModelTypeOpenAI / ModelTypeRAG / ...）
	ModelType string
	// Reason 命中的规则名称，用于日志/统计/可观测性
	Reason string
	// Options 工厂创建模型所需要的具体参数
	Options CreateOptions
}

// RouterStats 路由器运行统计。
type RouterStats struct {
	EmbeddingHit    int64 // L1 Embedding 命中次数（高置信度直接路由）
	EmbeddingMiss   int64 // L1 Embedding 未命中次数（透传到 L2）
	LLMClassified   int64 // L2 LLM 成功分类次数
	LLMFallback     int64 // L2 LLM 失败/超时降级次数
	KeywordShortcut int64 // 关键词短路次数
	LowConfidence   int64 // 低置信度回退次数
}

// HybridRouter 定义混合路由器接口。
// 输入：用户名 / 会话 ID / 用户问题 / 是否流式。
// 输出：一次路由决策，决策结果可直接交给 AIHelperManager 创建或切换模型。
type HybridRouter interface {
	Route(ctx context.Context, userName, sessionID, question string, stream bool) (RouteDecision, error)
}

// ——— 全局路由器单例 ———
// 通过函数变量注入（app.go 装配），避免 common/aihelper 直接依赖 service/router 造成循环引用。

var (
	globalRouter     HybridRouter
	globalRouterOnce sync.Once
	globalRouterMu   sync.RWMutex
	// newRouterFunc 由上层（app.go）注入，负责构造默认路由器实例。
	// 注入前调用 GetGlobalRouter 会 panic（预期内：启动顺序保证注入在前）。
	newRouterFunc func(ctx context.Context) HybridRouter
)

// SetRouterConstructor 注入默认路由器的构造函数（由 app.go 在启动时调用）。
func SetRouterConstructor(fn func(ctx context.Context) HybridRouter) {
	newRouterFunc = fn
}

// GetGlobalRouter 获取全局混合路由器。
func GetGlobalRouter() HybridRouter {
	globalRouterOnce.Do(func() {
		if newRouterFunc == nil {
			panic("aihelper: router constructor not set, call SetRouterConstructor before first use")
		}
		globalRouter = newRouterFunc(context.Background())
	})
	globalRouterMu.RLock()
	defer globalRouterMu.RUnlock()
	return globalRouter
}

// InitGlobalRouter 在进程启动阶段主动初始化全局路由器。
func InitGlobalRouter(ctx context.Context) {
	globalRouterOnce.Do(func() {
		if newRouterFunc == nil {
			panic("aihelper: router constructor not set, call SetRouterConstructor before InitGlobalRouter")
		}
		globalRouter = newRouterFunc(ctx)
	})
}

// SetGlobalRouter 注入自定义路由器（例如带成本统计、A/B 实验、模型质量评估的版本）。
func SetGlobalRouter(r HybridRouter) {
	if r == nil {
		return
	}
	GetGlobalRouter()
	globalRouterMu.Lock()
	globalRouter = r
	globalRouterMu.Unlock()
}
