package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/tools"
)

type testTool struct {
	name      string
	readOnly  bool
	calls     *atomic.Int32
	active    *atomic.Int32
	maxActive *atomic.Int32
	delay     time.Duration
}

func (t testTool) Name() string        { return t.name }
func (t testTool) Description() string { return "test" }
func (t testTool) ReadOnly() bool      { return t.readOnly }
func (t testTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`)
}
func (t testTool) Execute(ctx context.Context, _ json.RawMessage) (any, error) {
	t.calls.Add(1)
	current := t.active.Add(1)
	for {
		maximum := t.maxActive.Load()
		if current <= maximum || t.maxActive.CompareAndSwap(maximum, current) {
			break
		}
	}
	defer t.active.Add(-1)
	select {
	case <-time.After(t.delay):
		return map[string]string{"tool": t.name}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func newTestRegistry(tool testTool) *tools.Registry {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	_ = registry.Register(tool, "ops:read")
	return registry
}

func toolResponse(id, name, args string) llm.ChatResponse {
	return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
		ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args},
	}}}}
}

func finalResponse(content string) llm.ChatResponse {
	return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: content}}
}

func runContext() context.Context {
	return identity.NewContext(context.Background(), identity.Identity{
		Subject: "tester", TenantID: "tenant-a", Permissions: map[string]bool{"ops:read": true},
	})
}

func newTool(name string, readOnly bool) testTool {
	return testTool{name: name, readOnly: readOnly, calls: &atomic.Int32{}, active: &atomic.Int32{}, maxActive: &atomic.Int32{}, delay: 20 * time.Millisecond}
}

func TestLoopReturnsFinalAnswer(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: finalResponse("done")})
	loop := agent.NewLoop(model, newTestRegistry(newTool("read", true)), "mock", agent.Budget{})
	result, err := loop.Run(runContext(), []llm.Message{{Role: llm.RoleUser, Content: "question"}})
	if err != nil || result.Status != agent.StatusCompleted || result.Answer != "done" {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
}

func TestLoopMatchesParallelToolResults(t *testing.T) {
	one := newTool("one", true)
	two := newTool("two", true)
	two.active = one.active
	two.maxActive = one.maxActive
	registry := newTestRegistry(one)
	_ = registry.Register(two, "ops:read")
	first := finalResponse("")
	first.Message.ToolCalls = []llm.ToolCall{
		{ID: "call-1", Function: llm.FunctionCall{Name: "one", Arguments: `{"value":"a"}`}},
		{ID: "call-2", Function: llm.FunctionCall{Name: "two", Arguments: `{"value":"b"}`}},
	}
	model := mock.NewChatModel(mock.ChatStep{Response: first}, mock.ChatStep{Response: finalResponse("done")})
	loop := agent.NewLoop(model, registry, "mock", agent.Budget{})
	result, err := loop.Run(runContext(), nil)
	if err != nil || result.Status != agent.StatusCompleted {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	if one.maxActive.Load() < 2 {
		t.Fatal("read-only tools did not run concurrently")
	}
	messages := model.Requests()[1].Messages
	var toolMessages []llm.Message
	for _, message := range messages {
		if message.Role == llm.RoleTool {
			toolMessages = append(toolMessages, message)
		}
	}
	if len(toolMessages) != 2 || toolMessages[0].ToolCallID != "call-1" || toolMessages[1].ToolCallID != "call-2" {
		t.Fatalf("tool messages = %+v", toolMessages)
	}
}

func TestLoopRunsWriteToolsSequentially(t *testing.T) {
	tool := newTool("write", false)
	registry := newTestRegistry(tool)
	first := finalResponse("")
	first.Message.ToolCalls = []llm.ToolCall{
		{ID: "1", Function: llm.FunctionCall{Name: "write", Arguments: `{"value":"a"}`}},
		{ID: "2", Function: llm.FunctionCall{Name: "write", Arguments: `{"value":"b"}`}},
	}
	model := mock.NewChatModel(mock.ChatStep{Response: first}, mock.ChatStep{Response: finalResponse("done")})
	loop := agent.NewLoop(model, registry, "mock", agent.Budget{})
	if _, err := loop.Run(runContext(), nil); err != nil {
		t.Fatal(err)
	}
	if tool.maxActive.Load() != 1 {
		t.Fatalf("max active = %d", tool.maxActive.Load())
	}
}

func TestLoopStopsBeforeRepeatedToolCall(t *testing.T) {
	tool := newTool("read", true)
	response := toolResponse("call", "read", `{"value":"same"}`)
	model := mock.NewChatModel(mock.ChatStep{Response: response}, mock.ChatStep{Response: response})
	loop := agent.NewLoop(model, newTestRegistry(tool), "mock", agent.Budget{})
	result, err := loop.Run(runContext(), nil)
	if err != nil || result.Status != agent.StatusLoopDetected || tool.calls.Load() != 1 {
		t.Fatalf("status = %s, calls = %d, error = %v", result.Status, tool.calls.Load(), err)
	}
}

func TestLoopBudgetsPreventToolExecution(t *testing.T) {
	t.Run("steps", func(t *testing.T) {
		tool := newTool("read", true)
		model := mock.NewChatModel(mock.ChatStep{Response: toolResponse("1", "read", `{"value":"x"}`)})
		loop := agent.NewLoop(model, newTestRegistry(tool), "mock", agent.Budget{MaxSteps: 1})
		result, err := loop.Run(runContext(), nil)
		if err != nil || result.Status != agent.StatusMaxSteps || tool.calls.Load() != 0 {
			t.Fatalf("result = %+v, calls = %d", result, tool.calls.Load())
		}
	})
	t.Run("tokens", func(t *testing.T) {
		tool := newTool("read", true)
		response := toolResponse("1", "read", `{"value":"x"}`)
		response.Usage.TotalTokens = 10
		model := mock.NewChatModel(mock.ChatStep{Response: response})
		loop := agent.NewLoop(model, newTestRegistry(tool), "mock", agent.Budget{MaxTokens: 5})
		result, err := loop.Run(runContext(), nil)
		if err != nil || result.Status != agent.StatusTokenBudget || tool.calls.Load() != 0 {
			t.Fatalf("result = %+v, calls = %d", result, tool.calls.Load())
		}
	})
}

func TestLoopReturnsToolErrorToModel(t *testing.T) {
	tool := newTool("read", true)
	model := mock.NewChatModel(
		mock.ChatStep{Response: toolResponse("denied", "read", `{"value":"x"}`)},
		mock.ChatStep{Response: finalResponse("handled")},
	)
	loop := agent.NewLoop(model, newTestRegistry(tool), "mock", agent.Budget{})
	ctx := identity.NewContext(context.Background(), identity.Identity{Subject: "u", TenantID: "t"})
	result, err := loop.Run(ctx, nil)
	if err != nil || result.Status != agent.StatusCompleted {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	messages := model.Requests()[1].Messages
	last := messages[len(messages)-1]
	if last.ToolCallID != "denied" || !strings.Contains(last.Content, "permission_denied") {
		t.Fatalf("last message = %+v", last)
	}
}

func TestLoopTimeBudget(t *testing.T) {
	tool := newTool("read", true)
	tool.delay = time.Second
	model := mock.NewChatModel(mock.ChatStep{Response: toolResponse("1", "read", `{"value":"x"}`)})
	loop := agent.NewLoop(model, newTestRegistry(tool), "mock", agent.Budget{MaxDuration: 10 * time.Millisecond})
	result, err := loop.Run(runContext(), nil)
	if err != nil || result.Status != agent.StatusTimeBudget {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
}

func TestLoopModelError(t *testing.T) {
	want := errors.New("model unavailable")
	model := mock.NewChatModel(mock.ChatStep{Err: want})
	loop := agent.NewLoop(model, newTestRegistry(newTool("read", true)), "mock", agent.Budget{})
	result, err := loop.Run(runContext(), nil)
	if !errors.Is(err, want) || result.Status != agent.StatusModelError {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
}
