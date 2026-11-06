package mock_test

import (
	"context"
	"errors"
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
)

func TestDefaultChatModel(t *testing.T) {
	model := mock.DefaultChatModel()
	resp, err := model.Chat(context.Background(), llm.ChatRequest{
		Model:    "mock-model",
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "你好"}},
	})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Message.Role != llm.RoleAssistant || resp.Message.Content == "" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(model.Requests()) != 1 {
		t.Fatalf("recorded requests = %d, want 1", len(model.Requests()))
	}
}

func TestChatModelFollowsScript(t *testing.T) {
	wantErr := errors.New("temporary failure")
	model := mock.NewChatModel(
		mock.ChatStep{Err: wantErr},
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "success"}}},
	)

	if _, err := model.Chat(context.Background(), llm.ChatRequest{}); !errors.Is(err, wantErr) {
		t.Fatalf("first error = %v, want %v", err, wantErr)
	}
	resp, err := model.Chat(context.Background(), llm.ChatRequest{})
	if err != nil || resp.Message.Content != "success" {
		t.Fatalf("second response = %+v, error = %v", resp, err)
	}
	if _, err := model.Chat(context.Background(), llm.ChatRequest{}); !errors.Is(err, mock.ErrNoResponse) {
		t.Fatalf("exhausted error = %v, want %v", err, mock.ErrNoResponse)
	}
}

func TestChatModelHonorsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	model := mock.DefaultChatModel()
	if _, err := model.Chat(ctx, llm.ChatRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Chat() error = %v, want context.Canceled", err)
	}
	if len(model.Requests()) != 0 {
		t.Fatal("cancelled call should not be recorded")
	}
}
