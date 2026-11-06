package multiagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/tools"
)

func TestExpertReusesLoopWithPromptToolsAndHistory(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "分析完成", nil)},
		Usage:   llm.Usage{PromptTokens: 4, CompletionTokens: 3, TotalTokens: 7},
	}})
	registry := tools.NewRegistry(time.Second, 1024, nil)
	if err := registry.Register(staticTool{name: "repository_search"}, "repo:read"); err != nil {
		t.Fatal(err)
	}
	expert, err := NewExpert(ExpertConfig{
		Name: "analyst", SystemPrompt: "负责仓库影响分析", Model: model,
		ModelName: "mock-model", Registry: registry, MaxOutputBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "evaluator", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
	})
	history := []Handoff{{
		Status: StatusCompleted, Evidence: []Evidence{}, Confidence: 1,
		Artifacts: []string{}, NextAction: "继续", Answer: "既有结论", Agent: "requirements",
	}}
	handoff, result, err := expert.Run(ctx, Task{ID: "task-1", Input: "分析变更"}, history, agent.Budget{
		MaxSteps: 2, MaxTokens: 100, MaxDuration: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != agent.StatusCompleted || handoff.Answer != "分析完成" || result.Usage.TotalTokens != 7 {
		t.Fatalf("unexpected expert result: %+v %+v", result, handoff)
	}
	requests := model.Requests()
	if len(requests) != 1 {
		t.Fatalf("expected one model request, got %d", len(requests))
	}
	request := requests[0]
	if len(request.Tools) != 1 || request.Tools[0].Function.Name != "repository_search" {
		t.Fatalf("unexpected expert tool subset: %+v", request.Tools)
	}
	if !strings.Contains(request.Messages[0].Content, "负责仓库影响分析") ||
		!strings.Contains(request.Messages[0].Content, "JSON") {
		t.Fatalf("missing prompt or output constraint: %q", request.Messages[0].Content)
	}
	if !strings.Contains(request.Messages[1].Content, "既有结论") {
		t.Fatalf("structured history missing: %q", request.Messages[1].Content)
	}
}

func TestExpertRejectsInvalidOrOversizedOutput(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		limit   int
	}{
		{name: "invalid JSON", content: "plain text", limit: 1024},
		{name: "oversized", content: completedHandoffJSON(t, "超过限制", nil), limit: 16},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
				Message: llm.Message{Role: llm.RoleAssistant, Content: test.content},
			}})
			expert, err := NewExpert(ExpertConfig{
				Name: "analyst", SystemPrompt: "分析", Model: model,
				Registry: tools.NewRegistry(0, 0, nil), MaxOutputBytes: test.limit,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = expert.Run(context.Background(), Task{ID: "task-1", Input: "输入"}, nil, agent.Budget{})
			if err == nil {
				t.Fatal("expected output validation error")
			}
		})
	}
}

type staticTool struct {
	name string
}

func (t staticTool) Name() string        { return t.name }
func (t staticTool) Description() string { return "test tool" }
func (t staticTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t staticTool) ReadOnly() bool { return true }
func (t staticTool) Execute(context.Context, json.RawMessage) (any, error) {
	return map[string]string{"ok": "true"}, nil
}

func completedHandoffJSON(t *testing.T, answer string, evidence []Evidence) string {
	t.Helper()
	if evidence == nil {
		evidence = []Evidence{}
	}
	raw, err := json.Marshal(Handoff{
		Status: StatusCompleted, Evidence: evidence, Confidence: 0.9,
		Artifacts: []string{}, NextAction: "归档结果", Answer: answer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
