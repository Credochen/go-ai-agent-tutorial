package mock_test

import (
	"context"
	"fmt"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
)

func ExampleDefaultChatModel() {
	model := mock.DefaultChatModel()
	resp, _ := model.Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "你好"}},
	})
	fmt.Println(resp.Message.Content)
	// Output: 这是离线 Mock 的固定回答。
}
