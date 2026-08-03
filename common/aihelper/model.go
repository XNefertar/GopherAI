package aihelper

import (
	appconfig "GopherAI/config"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/cloudwego/eino-ext/components/model/ollama"
	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type StreamCallback func(msg string)

// AIModel 定义AI模型接口
type AIModel interface {
	GenerateResponse(ctx context.Context, messages []*schema.Message) (*schema.Message, error)
	StreamResponse(ctx context.Context, messages []*schema.Message, cb StreamCallback) (string, error)
	GetModelType() string
}

// =================== OpenAI 实现 ===================
type OpenAIModel struct {
	llm model.ToolCallingChatModel
}

func NewOpenAIModel(ctx context.Context, opts CreateOptions) (*OpenAIModel, error) {
	_, ok := opts.(OpenAIOptions)
	if !ok {
		return nil, fmt.Errorf("OpenAIOptions expected")
	}

	llm, err := NewMainChatLLM(ctx)
	if err != nil {
		return nil, err
	}

	return &OpenAIModel{llm: llm}, nil
}

func (o *OpenAIModel) GenerateResponse(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
	resp, err := o.llm.Generate(ctx, messages)
	if err != nil {
		return nil, fmt.Errorf("openai generate failed: %v", err)
	}
	return resp, nil
}

func (o *OpenAIModel) StreamResponse(ctx context.Context, messages []*schema.Message, cb StreamCallback) (string, error) {
	stream, err := o.llm.Stream(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("openai stream failed: %v", err)
	}
	defer stream.Close()

	var fullResp strings.Builder

	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("openai stream recv failed: %v", err)
		}
		if len(msg.Content) > 0 {
			fullResp.WriteString(msg.Content) // 聚合

			cb(msg.Content) // 实时调用cb函数，方便主动发送给前端
		}
	}

	return fullResp.String(), nil //返回完整内容，方便后续存储
}

func (o *OpenAIModel) GetModelType() string { return "1" }

// =================== 视觉多模态工具函数 ===================

// newVisionChatLLM 创建视觉多模态聊天模型。
// 优先使用 VISION_* 环境变量，未配置则回退到 OPENAI_* 主模型。
func newVisionChatLLM(ctx context.Context) (model.ToolCallingChatModel, error) {
	mc := appconfig.GetConfig().Model
	key := mc.VisionKey
	if key == "" {
		key = mc.OpenAIKey
	}
	modelName := mc.VisionModel
	if modelName == "" {
		modelName = mc.OpenAIModel
	}
	baseURL := mc.VisionBaseURL
	if baseURL == "" {
		baseURL = mc.OpenAIBaseURL
	}

	if key == "" {
		return nil, fmt.Errorf("VISION_API_KEY or OPENAI_API_KEY is empty")
	}
	if modelName == "" {
		return nil, fmt.Errorf("VISION_MODEL_NAME or OPENAI_MODEL_NAME is empty")
	}
	if baseURL == "" {
		return nil, fmt.Errorf("VISION_BASE_URL or OPENAI_BASE_URL is empty")
	}

	llm, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL: baseURL,
		Model:   modelName,
		APIKey:  key,
	})
	if err != nil {
		return nil, fmt.Errorf("create vision chat model failed: %v", err)
	}
	return llm, nil
}

// NewVisionLLM 对外暴露视觉模型创建。
func NewVisionLLM(ctx context.Context) (model.ToolCallingChatModel, error) {
	return newVisionChatLLM(ctx)
}

// StreamFromLLM 对任意 ToolCallingChatModel 执行流式调用，
// 通过 cb 实时推送，最终返回聚合完整内容。
func StreamFromLLM(ctx context.Context, llm model.ToolCallingChatModel, messages []*schema.Message, cb StreamCallback) (string, error) {
	stream, err := llm.Stream(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("llm stream failed: %v", err)
	}
	defer stream.Close()

	var fullResp strings.Builder
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("llm stream recv failed: %v", err)
		}
		if len(msg.Content) > 0 {
			fullResp.WriteString(msg.Content)
			if cb != nil {
				cb(msg.Content)
			}
		}
	}
	return fullResp.String(), nil
}

// =================== Ollama 实现 ===================

// OllamaModel Ollama模型实现
type OllamaModel struct {
	llm model.ToolCallingChatModel
}

func NewOllamaModel(ctx context.Context, baseURL, modelName string) (*OllamaModel, error) {
	llm, err := ollama.NewChatModel(ctx, &ollama.ChatModelConfig{
		BaseURL: baseURL,
		Model:   modelName,
	})
	if err != nil {
		return nil, fmt.Errorf("create ollama model failed: %v", err)
	}
	return &OllamaModel{llm: llm}, nil
}

func (o *OllamaModel) GenerateResponse(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
	resp, err := o.llm.Generate(ctx, messages)
	if err != nil {
		return nil, fmt.Errorf("ollama generate failed: %v", err)
	}
	return resp, nil
}

func (o *OllamaModel) StreamResponse(ctx context.Context, messages []*schema.Message, cb StreamCallback) (string, error) {
	stream, err := o.llm.Stream(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("ollama stream failed: %v", err)
	}
	defer stream.Close()
	var fullResp strings.Builder
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("openai stream recv failed: %v", err)
		}
		if len(msg.Content) > 0 {
			fullResp.WriteString(msg.Content) // 聚合
			cb(msg.Content)                   // 实时调用cb函数，方便主动发送给前端
		}
	}
	return fullResp.String(), nil //返回完整内容，方便后续存储
}

func (o *OllamaModel) GetModelType() string { return "4" }

// =================== 共享 LLM 构造器 ===================

// NewMainChatLLM 创建主聊天模型（OpenAI 兼容接口），供上层 RAG/MCP 模型复用。
func NewMainChatLLM(ctx context.Context) (model.ToolCallingChatModel, error) {
	mc := appconfig.GetConfig().Model
	key := mc.OpenAIKey
	modelName := mc.OpenAIModel
	baseURL := mc.OpenAIBaseURL

	if key == "" {
		return nil, fmt.Errorf("OPENAI_API_KEY is empty")
	}
	if modelName == "" {
		return nil, fmt.Errorf("OPENAI_MODEL_NAME is empty")
	}
	if baseURL == "" {
		return nil, fmt.Errorf("OPENAI_BASE_URL is empty")
	}

	llm, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL: baseURL,
		Model:   modelName,
		APIKey:  key,
	})
	if err != nil {
		return nil, fmt.Errorf("create main chat model failed: %v", err)
	}
	return llm, nil
}
