package llm

import (
	"context"
	"encoding/json"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolSpec struct {
	Type     string           `json:"type"`
	Function ToolFunctionSpec `json:"function"`
}

type ToolFunctionSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type ChatRequest struct {
	Model    string     `json:"model"`
	Messages []Message  `json:"messages"`
	Tools    []ToolSpec `json:"tools,omitempty"`
	Stream   bool       `json:"stream,omitempty"`
}

type ChatResponse struct {
	ID           string  `json:"id"`
	Model        string  `json:"model"`
	Created      int64   `json:"created"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
	Usage        Usage   `json:"usage"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type ChatChunk struct {
	ID           string  `json:"id"`
	Model        string  `json:"model"`
	Delta        Message `json:"delta"`
	FinishReason string  `json:"finish_reason,omitempty"`
	Usage        *Usage  `json:"usage,omitempty"`
}

type ChatStream interface {
	Recv() (ChatChunk, error)
	Close() error
}

type ChatModel interface {
	Chat(context.Context, ChatRequest) (ChatResponse, error)
}

type StreamChatModel interface {
	Stream(context.Context, ChatRequest) (ChatStream, error)
}

type EmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type EmbedResponse struct {
	Model      string      `json:"model"`
	Embeddings [][]float32 `json:"embeddings"`
	Usage      Usage       `json:"usage"`
}

type Embedder interface {
	Embed(context.Context, EmbedRequest) (EmbedResponse, error)
}

type RerankDocument struct {
	ID   string
	Text string
}

type RerankRequest struct {
	Model     string
	Query     string
	Documents []RerankDocument
}

type RerankResult struct {
	DocumentID string
	Score      float64
}

type Reranker interface {
	Rerank(context.Context, RerankRequest) ([]RerankResult, error)
}
