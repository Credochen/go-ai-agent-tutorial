//go:build live

package integration_test

import (
	"context"
	"os"
	"testing"
	"time"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/openai"
)

func TestOpenAICompatibleLive(t *testing.T) {
	baseURL := os.Getenv("LLM_BASE_URL")
	apiKey := os.Getenv("LLM_API_KEY")
	model := os.Getenv("LLM_MODEL")
	if baseURL == "" || apiKey == "" || model == "" {
		t.Skip("set LLM_BASE_URL, LLM_API_KEY and LLM_MODEL to run live test")
	}
	client, err := openai.NewClient(openai.Config{BaseURL: baseURL, APIKey: apiKey, Model: model, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	resp, err := client.Chat(ctx, llm.ChatRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: "只回答 OK"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content == "" {
		t.Fatal("live model returned empty content")
	}
}
