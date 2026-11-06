package mock

import (
	"context"
	"errors"
	"sync"

	"go-ai-agent/internal/llm"
)

var ErrNoResponse = errors.New("mock: no scripted response remaining")

type ChatStep struct {
	Response llm.ChatResponse
	Err      error
}

type ChatModel struct {
	mu       sync.Mutex
	steps    []ChatStep
	requests []llm.ChatRequest
	repeat   bool
}

func NewChatModel(steps ...ChatStep) *ChatModel {
	return &ChatModel{steps: append([]ChatStep(nil), steps...)}
}

func (m *ChatModel) Chat(ctx context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return llm.ChatResponse{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, req)
	if len(m.steps) == 0 {
		return llm.ChatResponse{}, ErrNoResponse
	}

	step := m.steps[0]
	if !m.repeat {
		m.steps = m.steps[1:]
	}
	return step.Response, step.Err
}

func (m *ChatModel) Requests() []llm.ChatRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]llm.ChatRequest(nil), m.requests...)
}

func DefaultChatModel() *ChatModel {
	model := NewChatModel(ChatStep{Response: llm.ChatResponse{
		ID:      "mock-chat-1",
		Model:   "mock-model",
		Message: llm.Message{Role: llm.RoleAssistant, Content: "这是离线 Mock 的固定回答。"},
		Usage:   llm.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
	}})
	model.repeat = true
	return model
}
