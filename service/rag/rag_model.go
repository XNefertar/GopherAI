package rag

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"

	"GopherAI/common/aihelper"
	"GopherAI/common/rag"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// RAGModel RAG 检索增强生成模型，实现 aihelper.AIModel 接口。
type RAGModel struct {
	llm      model.ToolCallingChatModel
	username string
	kbID     string
}

// NewRAGModel 创建 RAG 模型实例。
func NewRAGModel(ctx context.Context, username, kbID string) (*RAGModel, error) {
	llm, err := aihelper.NewMainChatLLM(ctx)
	if err != nil {
		return nil, fmt.Errorf("create rag chat model failed: %v", err)
	}
	return &RAGModel{
		llm:      llm,
		username: username,
		kbID:     kbID,
	}, nil
}

func (o *RAGModel) GenerateResponse(ctx context.Context, messages []*schema.Message) (*schema.Message, error) {
	ragQuery, err := rag.NewRAGQuery(ctx, o.kbID)
	if err != nil {
		log.Printf("Failed to create RAG query (user may not have uploaded file): %v", err)
		resp, err := o.llm.Generate(ctx, messages)
		if err != nil {
			return nil, fmt.Errorf("ali rag generate failed: %v", err)
		}
		return resp, nil
	}

	if len(messages) == 0 {
		return nil, fmt.Errorf("no messages provided")
	}
	lastMessage := messages[len(messages)-1]
	query := lastMessage.Content

	docs, err := ragQuery.RetrieveDocuments(ctx, query)
	if err != nil {
		log.Printf("Failed to retrieve documents: %v", err)
		resp, err := o.llm.Generate(ctx, messages)
		if err != nil {
			return nil, fmt.Errorf("ali rag generate failed: %v", err)
		}
		return resp, nil
	}

	ragPrompt := rag.BuildRAGPrompt(query, docs)
	ragMessages := make([]*schema.Message, len(messages))
	copy(ragMessages, messages)
	ragMessages[len(ragMessages)-1] = &schema.Message{
		Role:    schema.User,
		Content: ragPrompt,
	}

	resp, err := o.llm.Generate(ctx, ragMessages)
	if err != nil {
		return nil, fmt.Errorf("ali rag generate failed: %v", err)
	}
	return resp, nil
}

func (o *RAGModel) StreamResponse(ctx context.Context, messages []*schema.Message, cb aihelper.StreamCallback) (string, error) {
	ragQuery, err := rag.NewRAGQuery(ctx, o.kbID)
	if err != nil {
		log.Printf("Failed to create RAG query (user may not have uploaded file): %v", err)
		return o.streamWithoutRAG(ctx, messages, cb)
	}

	if len(messages) == 0 {
		return "", fmt.Errorf("no messages provided")
	}
	lastMessage := messages[len(messages)-1]
	query := lastMessage.Content

	docs, err := ragQuery.RetrieveDocuments(ctx, query)
	if err != nil {
		log.Printf("Failed to retrieve documents: %v", err)
		return o.streamWithoutRAG(ctx, messages, cb)
	}

	ragPrompt := rag.BuildRAGPrompt(query, docs)
	ragMessages := make([]*schema.Message, len(messages))
	copy(ragMessages, messages)
	ragMessages[len(ragMessages)-1] = &schema.Message{
		Role:    schema.User,
		Content: ragPrompt,
	}

	stream, err := o.llm.Stream(ctx, ragMessages)
	if err != nil {
		return "", fmt.Errorf("ali rag stream failed: %v", err)
	}
	defer stream.Close()

	var fullResp strings.Builder
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("ali rag stream recv failed: %v", err)
		}
		if len(msg.Content) > 0 {
			fullResp.WriteString(msg.Content)
			cb(msg.Content)
		}
	}
	return fullResp.String(), nil
}

func (o *RAGModel) streamWithoutRAG(ctx context.Context, messages []*schema.Message, cb aihelper.StreamCallback) (string, error) {
	stream, err := o.llm.Stream(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("ali rag stream failed: %v", err)
	}
	defer stream.Close()

	var fullResp strings.Builder
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("ali rag stream recv failed: %v", err)
		}
		if len(msg.Content) > 0 {
			fullResp.WriteString(msg.Content)
			cb(msg.Content)
		}
	}
	return fullResp.String(), nil
}

func (o *RAGModel) GetModelType() string { return "2" }
