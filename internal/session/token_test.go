package session_test

import (
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/session"
)

func TestTrimPreservesSystemAndRecentMessages(t *testing.T) {
	messages := []llm.Message{
		{Role: llm.RoleSystem, Content: "system"},
		{Role: llm.RoleUser, Content: "old question"},
		{Role: llm.RoleAssistant, Content: "old answer"},
		{Role: llm.RoleUser, Content: "new question"},
	}
	budget := session.EstimateTokens(messages[0]) + session.EstimateTokens(messages[2]) + session.EstimateTokens(messages[3])
	trimmed := session.Trim(messages, budget)
	if len(trimmed) != 3 || trimmed[0].Content != "system" || trimmed[1].Content != "old answer" || trimmed[2].Content != "new question" {
		t.Fatalf("unexpected messages: %+v", trimmed)
	}
}

func TestTrimAlwaysKeepsLatestMessage(t *testing.T) {
	messages := []llm.Message{{Role: llm.RoleUser, Content: "a very long message"}}
	trimmed := session.Trim(messages, 1)
	if len(trimmed) != 1 {
		t.Fatalf("latest message was dropped: %+v", trimmed)
	}
}

func TestEstimateTokensIsOnlyAnEstimate(t *testing.T) {
	english := session.EstimateTokens(llm.Message{Content: "abcd"})
	chinese := session.EstimateTokens(llm.Message{Content: "中"})
	if english != 3 || chinese != 3 {
		t.Fatalf("english = %d, chinese = %d", english, chinese)
	}
}
