package multiagent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/tools"
)

func TestSupervisorCompletesAndAggregatesUsage(t *testing.T) {
	analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "分析完成", nil)},
		Usage:   llm.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
	}})
	supervisor := newTestSupervisor(t, Budget{MaxTokens: 20, MaxSteps: 3, MaxDuration: time.Second}, nil, analyst)
	result, err := supervisor.Run(context.Background(), Task{ID: "task-1", Input: "分析需求"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCompleted || result.Answer != "分析完成" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Usage.TotalTokens != 5 || result.ModelSteps != 1 || len(result.Handoffs) != 1 {
		t.Fatalf("metrics were not aggregated: %+v", result)
	}
	if result.Handoffs[0].Agent != "analyst" {
		t.Fatalf("trusted agent attribution missing: %+v", result.Handoffs[0])
	}
}

func TestSupervisorHandsOffStructuredState(t *testing.T) {
	evidence := []Evidence{{Claim: "rollback", Value: "required", Source: "analysis"}}
	analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "tester", evidence)},
		Usage:   llm.Usage{TotalTokens: 3},
	}})
	testerModel := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "测试完成", evidence)},
		Usage:   llm.Usage{TotalTokens: 4},
	}})
	tester, err := NewExpert(ExpertConfig{
		Name: "tester", SystemPrompt: "测试", Model: testerModel, Registry: tools.NewRegistry(0, 0, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newTestSupervisor(t, Budget{
		MaxTokens: 20, MaxSteps: 4, MaxDuration: time.Second, MaxHandoffs: 2,
	}, nil, analyst, tester)
	result, err := supervisor.Run(context.Background(), Task{ID: "task-2", Input: "分析并测试"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCompleted || result.HandoffCount != 1 || len(result.Handoffs) != 2 {
		t.Fatalf("handoff state mismatch: %+v", result)
	}
	if result.Usage.TotalTokens != 7 || result.ModelSteps != 2 {
		t.Fatalf("cross-expert metrics mismatch: %+v", result)
	}
	requests := testerModel.Requests()
	if len(requests) != 1 {
		t.Fatalf("expected one tester request, got %d", len(requests))
	}
	var input struct {
		Task     Task      `json:"task"`
		Handoffs []Handoff `json:"handoffs"`
	}
	if err := json.Unmarshal([]byte(requests[0].Messages[1].Content), &input); err != nil {
		t.Fatalf("expert input is not structured JSON: %v", err)
	}
	if input.Task.ID != "task-2" || len(input.Handoffs) != 1 {
		t.Fatalf("structured task history not forwarded: %+v", input)
	}
	if !reflect.DeepEqual(input.Handoffs[0], result.Handoffs[0]) {
		t.Fatalf("handoff fields changed during forwarding: got %+v want %+v", input.Handoffs[0], result.Handoffs[0])
	}
}

func TestSupervisorEnforcesLimits(t *testing.T) {
	t.Run("handoffs", func(t *testing.T) {
		first := scriptedExpert(t, "first", mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "second", nil)},
		}})
		second := scriptedExpert(t, "second", mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "third", nil)},
		}})
		third := scriptedExpert(t, "third")
		supervisor := newTestSupervisor(t, Budget{
			MaxTokens: 100, MaxSteps: 5, MaxDuration: time.Second, MaxHandoffs: 1,
		}, nil, first, second, third)
		result, err := supervisor.Run(context.Background(), Task{ID: "limit", Input: "连续交接"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusHandoffLimit || result.HandoffCount != 1 || len(result.Handoffs) != 2 {
			t.Fatalf("handoff limit not enforced: %+v", result)
		}
	})

	t.Run("tokens", func(t *testing.T) {
		analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "超预算", nil)},
			Usage:   llm.Usage{TotalTokens: 9},
		}})
		supervisor := newTestSupervisor(t, Budget{
			MaxTokens: 8, MaxSteps: 3, MaxDuration: time.Second,
		}, nil, analyst)
		result, err := supervisor.Run(context.Background(), Task{ID: "tokens", Input: "任务"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusBudgetExceeded || result.Usage.TotalTokens != 9 {
			t.Fatalf("global token limit not enforced after final answer: %+v", result)
		}
	})

	t.Run("steps", func(t *testing.T) {
		first := scriptedExpert(t, "first", mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "second", nil)},
		}})
		secondModel := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "不应执行", nil)},
		}})
		second, err := NewExpert(ExpertConfig{
			Name: "second", SystemPrompt: "第二专家", Model: secondModel, Registry: tools.NewRegistry(0, 0, nil),
		})
		if err != nil {
			t.Fatal(err)
		}
		supervisor := newTestSupervisor(t, Budget{
			MaxTokens: 100, MaxSteps: 1, MaxDuration: time.Second, MaxHandoffs: 2,
		}, nil, first, second)
		result, err := supervisor.Run(context.Background(), Task{ID: "steps", Input: "任务"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusBudgetExceeded || len(secondModel.Requests()) != 0 {
			t.Fatalf("global step limit not enforced before next expert: %+v", result)
		}
	})

	t.Run("duration", func(t *testing.T) {
		expert, err := NewExpert(ExpertConfig{
			Name: "slow", SystemPrompt: "慢专家", Model: blockingModel{}, Registry: tools.NewRegistry(0, 0, nil),
		})
		if err != nil {
			t.Fatal(err)
		}
		supervisor := newTestSupervisor(t, Budget{
			MaxTokens: 100, MaxSteps: 3, MaxDuration: 20 * time.Millisecond,
		}, nil, expert)
		result, err := supervisor.Run(context.Background(), Task{ID: "duration", Input: "任务"})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != StatusBudgetExceeded {
			t.Fatalf("global duration not enforced: %+v", result)
		}
	})
}

func TestSupervisorCountsModelRouteInGlobalSteps(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "不应执行", nil)},
	}})
	expert, err := NewExpert(ExpertConfig{
		Name: "analyst", SystemPrompt: "分析", Model: model, Registry: tools.NewRegistry(0, 0, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewRouter(RouterConfig{
		Experts: []string{"analyst"}, Classifier: &classifierStub{classification: Classification{Expert: "analyst"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorConfig{
		Experts: []*Expert{expert}, Router: router,
		Budget: Budget{MaxTokens: 20, MaxSteps: 1, MaxDuration: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Run(context.Background(), Task{ID: "route-budget", Input: "任务"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusBudgetExceeded || result.ModelSteps != 1 || len(model.Requests()) != 0 {
		t.Fatalf("model route escaped global step budget: %+v", result)
	}
}

func TestSupervisorHandlesRouteDeadlineAndCallerCancellation(t *testing.T) {
	t.Run("route deadline", func(t *testing.T) {
		expert := scriptedExpert(t, "analyst")
		router, err := NewRouter(RouterConfig{
			Experts: []string{"analyst"}, Classifier: blockingClassifier{},
		})
		if err != nil {
			t.Fatal(err)
		}
		supervisor, err := NewSupervisor(SupervisorConfig{
			Experts: []*Expert{expert}, Router: router,
			Budget: Budget{MaxDuration: 20 * time.Millisecond},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := supervisor.Run(context.Background(), Task{ID: "route-timeout", Input: "任务"})
		if err != nil || result.Status != StatusBudgetExceeded {
			t.Fatalf("route deadline must exhaust budget: %+v, %v", result, err)
		}
	})

	t.Run("caller cancellation", func(t *testing.T) {
		expert := scriptedExpert(t, "analyst")
		supervisor := newTestSupervisor(t, Budget{MaxDuration: time.Second}, nil, expert)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := supervisor.Run(ctx, Task{ID: "cancel", Input: "任务"})
		if !errors.Is(err, context.Canceled) || result.Status != StatusFailed {
			t.Fatalf("caller cancellation is not a budget timeout: %+v, %v", result, err)
		}
	})
}

func TestSupervisorPropagatesCallerDeadline(t *testing.T) {
	for _, test := range []struct {
		name  string
		build func(*testing.T) *Supervisor
	}{
		{name: "routing", build: func(t *testing.T) *Supervisor {
			expert := scriptedExpert(t, "analyst")
			router, err := NewRouter(RouterConfig{Experts: []string{"analyst"}, Classifier: blockingClassifier{}})
			if err != nil {
				t.Fatal(err)
			}
			supervisor, err := NewSupervisor(SupervisorConfig{
				Experts: []*Expert{expert}, Router: router, Budget: Budget{MaxDuration: time.Second},
			})
			if err != nil {
				t.Fatal(err)
			}
			return supervisor
		}},
		{name: "expert", build: func(t *testing.T) *Supervisor {
			expert, err := NewExpert(ExpertConfig{
				Name: "slow", SystemPrompt: "慢专家", Model: blockingModel{}, Registry: tools.NewRegistry(0, 0, nil),
			})
			if err != nil {
				t.Fatal(err)
			}
			return newTestSupervisor(t, Budget{MaxDuration: time.Second}, nil, expert)
		}},
		{name: "adjudication", build: func(t *testing.T) *Supervisor {
			return newConflictingSupervisor(t, Budget{MaxDuration: time.Second, MaxHandoffs: 1}, blockingAdjudicator{})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			result, err := test.build(t).Run(ctx, Task{ID: "caller-deadline", Input: "任务"})
			if !errors.Is(err, context.DeadlineExceeded) || result.Status != StatusFailed {
				t.Fatalf("caller deadline must propagate: %+v, %v", result, err)
			}
		})
	}
}

func TestSupervisorDoesNotSwallowCancellation(t *testing.T) {
	t.Run("model returns success after cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		model := cancelModel{cancel: cancel, content: completedHandoffJSON(t, "不应成功", nil)}
		expert, err := NewExpert(ExpertConfig{
			Name: "analyst", SystemPrompt: "分析", Model: model, Registry: tools.NewRegistry(0, 0, nil),
		})
		if err != nil {
			t.Fatal(err)
		}
		supervisor := newTestSupervisor(t, Budget{MaxDuration: time.Second}, nil, expert)
		result, err := supervisor.Run(ctx, Task{ID: "late-model", Input: "任务"})
		if !errors.Is(err, context.Canceled) || result.Status != StatusFailed {
			t.Fatalf("late model answer must not complete: %+v, %v", result, err)
		}
	})

	t.Run("tool observes cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		registry := tools.NewRegistry(0, 0, nil)
		if err := registry.Register(cancelTool{cancel: cancel}, "repo:read"); err != nil {
			t.Fatal(err)
		}
		model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
				ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "cancel", Arguments: `{}`},
			}},
		}}})
		expert, err := NewExpert(ExpertConfig{
			Name: "analyst", SystemPrompt: "分析", Model: model, Registry: registry,
		})
		if err != nil {
			t.Fatal(err)
		}
		supervisor := newTestSupervisor(t, Budget{MaxDuration: time.Second}, nil, expert)
		ctx = identity.NewContext(ctx, identity.Identity{
			Subject: "tester", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
		})
		result, err := supervisor.Run(ctx, Task{ID: "cancel-tool", Input: "任务"})
		if !errors.Is(err, context.Canceled) || result.Status != StatusFailed {
			t.Fatalf("tool cancellation must propagate: %+v, %v", result, err)
		}
	})
}

func TestSupervisorRejectsLateAdjudication(t *testing.T) {
	analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "reviewer", []Evidence{
			{Claim: "rollback", Value: "required", Source: "analysis"},
		})},
	}})
	reviewer := scriptedExpert(t, "reviewer", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "无需回滚", []Evidence{
			{Claim: "rollback", Value: "not-required", Source: "review"},
		})},
	}})
	supervisor := newTestSupervisor(t, Budget{
		MaxDuration: 20 * time.Millisecond, MaxHandoffs: 1,
	}, blockingAdjudicator{}, analyst, reviewer)
	result, err := supervisor.Run(context.Background(), Task{ID: "late-human", Input: "审查"})
	if err != nil || result.Status != StatusBudgetExceeded {
		t.Fatalf("late adjudication must not complete: %+v, %v", result, err)
	}
}

func TestSupervisorAdjudicationContextErrors(t *testing.T) {
	t.Run("deadline error", func(t *testing.T) {
		supervisor := newConflictingSupervisor(t, Budget{
			MaxDuration: 20 * time.Millisecond, MaxHandoffs: 1,
		}, contextAdjudicator{})
		result, err := supervisor.Run(context.Background(), Task{ID: "deadline-error", Input: "审查"})
		if err != nil || result.Status != StatusBudgetExceeded {
			t.Fatalf("adjudicator deadline error must map to budget: %+v, %v", result, err)
		}
	})

	t.Run("cancellation error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		supervisor := newConflictingSupervisor(t, Budget{
			MaxDuration: time.Second, MaxHandoffs: 1,
		}, cancelAdjudicator{cancel: cancel})
		result, err := supervisor.Run(ctx, Task{ID: "cancel-error", Input: "审查"})
		if !errors.Is(err, context.Canceled) || result.Status != StatusFailed {
			t.Fatalf("adjudicator cancellation must remain cancellation: %+v, %v", result, err)
		}
	})
}

func TestSupervisorConflictRequiresHumanOrAdjudication(t *testing.T) {
	for _, test := range []struct {
		name        string
		adjudicator Adjudicator
		status      Status
		corrections int
	}{
		{name: "human required", status: StatusNeedsHuman},
		{name: "adjudicated", adjudicator: adjudicatorStub{
			decision: Adjudication{Answer: "人工选择保留回滚", Corrected: true},
		}, status: StatusCompleted, corrections: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
				Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "reviewer", []Evidence{
					{Claim: "rollback", Value: "required", Source: "analysis"},
				})},
			}})
			reviewer := scriptedExpert(t, "reviewer", mock.ChatStep{Response: llm.ChatResponse{
				Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "无需回滚", []Evidence{
					{Claim: "rollback", Value: "not-required", Source: "review"},
				})},
			}})
			supervisor := newTestSupervisor(t, Budget{
				MaxTokens: 100, MaxSteps: 5, MaxDuration: time.Second, MaxHandoffs: 2,
			}, test.adjudicator, analyst, reviewer)
			result, err := supervisor.Run(context.Background(), Task{ID: "conflict", Input: "审查"})
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != test.status || result.HumanCorrections != test.corrections {
				t.Fatalf("unexpected adjudication result: %+v", result)
			}
			if len(result.Conflicts) != 1 || len(result.Conflicts[0].Values) != 2 {
				t.Fatalf("conflicts were not preserved: %+v", result.Conflicts)
			}
		})
	}
}

func TestSupervisorCountsToolFailures(t *testing.T) {
	analyst := scriptedExpert(t, "analyst",
		mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
				ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "missing", Arguments: `{}`},
			}}},
			Usage: llm.Usage{TotalTokens: 2},
		}},
		mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "记录工具失败", nil)},
			Usage:   llm.Usage{TotalTokens: 2},
		}},
	)
	supervisor := newTestSupervisor(t, Budget{MaxTokens: 20, MaxSteps: 3, MaxDuration: time.Second}, nil, analyst)
	result, err := supervisor.Run(context.Background(), Task{ID: "tools", Input: "调用工具"})
	if err != nil {
		t.Fatal(err)
	}
	if result.ToolCalls != 1 || result.ToolFailures != 1 {
		t.Fatalf("tool failure metrics mismatch: %+v", result)
	}
}

func TestSupervisorDoesNotCountNullErrorAsToolFailure(t *testing.T) {
	registry := tools.NewRegistry(0, 0, nil)
	if err := registry.Register(errorPayloadTool{staticTool{name: "payload"}}, "repo:read"); err != nil {
		t.Fatal(err)
	}
	model := mock.NewChatModel(
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
				ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "payload", Arguments: `{}`},
			}},
		}}},
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "成功", nil),
		}}},
	)
	expert, err := NewExpert(ExpertConfig{
		Name: "analyst", SystemPrompt: "分析", Model: model, Registry: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor := newTestSupervisor(t, Budget{MaxDuration: time.Second}, nil, expert)
	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "tester", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
	})
	result, err := supervisor.Run(ctx, Task{ID: "null-error", Input: "任务"})
	if err != nil {
		t.Fatal(err)
	}
	if result.ToolCalls != 1 || result.ToolFailures != 0 {
		t.Fatalf("null error must remain a successful tool result: %+v", result)
	}
}

func TestSupervisorReturnsExpertErrorWithPartialResult(t *testing.T) {
	analyst := scriptedExpert(t, "analyst", mock.ChatStep{Err: errors.New("model unavailable")})
	supervisor := newTestSupervisor(t, Budget{MaxTokens: 20, MaxSteps: 3, MaxDuration: time.Second}, nil, analyst)
	result, err := supervisor.Run(context.Background(), Task{ID: "failure", Input: "任务"})
	if err == nil {
		t.Fatal("expected model error")
	}
	if result.Status != StatusFailed {
		t.Fatalf("expected failed result, got %+v", result)
	}
}

func scriptedExpert(t *testing.T, name string, steps ...mock.ChatStep) *Expert {
	t.Helper()
	expert, err := NewExpert(ExpertConfig{
		Name: name, SystemPrompt: name + " prompt", Model: mock.NewChatModel(steps...),
		ModelName: "mock-model", Registry: tools.NewRegistry(0, 0, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	return expert
}

func newTestSupervisor(
	t *testing.T,
	budget Budget,
	adjudicator Adjudicator,
	experts ...*Expert,
) *Supervisor {
	t.Helper()
	names := make([]string, 0, len(experts))
	for _, expert := range experts {
		names = append(names, expert.Name())
	}
	router, err := NewRouter(RouterConfig{Experts: names, Fallback: names[0]})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorConfig{
		Experts: experts, Router: router, Budget: budget, Adjudicator: adjudicator,
	})
	if err != nil {
		t.Fatal(err)
	}
	return supervisor
}

func handoffJSON(t *testing.T, next string, evidence []Evidence) string {
	t.Helper()
	if evidence == nil {
		evidence = []Evidence{}
	}
	raw, err := json.Marshal(Handoff{
		Status: StatusHandoff, Evidence: evidence, Confidence: 0.8,
		Artifacts: []string{}, NextAction: "交给下一专家", NextExpert: next,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newConflictingSupervisor(t *testing.T, budget Budget, adjudicator Adjudicator) *Supervisor {
	t.Helper()
	analyst := scriptedExpert(t, "analyst", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: handoffJSON(t, "reviewer", []Evidence{
			{Claim: "rollback", Value: "required", Source: "analysis"},
		})},
	}})
	reviewer := scriptedExpert(t, "reviewer", mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: completedHandoffJSON(t, "无需回滚", []Evidence{
			{Claim: "rollback", Value: "not-required", Source: "review"},
		})},
	}})
	return newTestSupervisor(t, budget, adjudicator, analyst, reviewer)
}

type contextAdjudicator struct{}

func (contextAdjudicator) Adjudicate(ctx context.Context, _ AdjudicationRequest) (Adjudication, error) {
	<-ctx.Done()
	return Adjudication{}, ctx.Err()
}

type cancelAdjudicator struct {
	cancel context.CancelFunc
}

func (a cancelAdjudicator) Adjudicate(ctx context.Context, _ AdjudicationRequest) (Adjudication, error) {
	a.cancel()
	return Adjudication{}, ctx.Err()
}

type adjudicatorStub struct {
	decision Adjudication
}

func (s adjudicatorStub) Adjudicate(context.Context, AdjudicationRequest) (Adjudication, error) {
	return s.decision, nil
}

type blockingModel struct{}

func (blockingModel) Chat(ctx context.Context, _ llm.ChatRequest) (llm.ChatResponse, error) {
	<-ctx.Done()
	return llm.ChatResponse{}, ctx.Err()
}

type blockingClassifier struct{}

func (blockingClassifier) Classify(ctx context.Context, _ string, _ []string) (Classification, error) {
	<-ctx.Done()
	return Classification{}, ctx.Err()
}

type blockingAdjudicator struct{}

func (blockingAdjudicator) Adjudicate(ctx context.Context, _ AdjudicationRequest) (Adjudication, error) {
	<-ctx.Done()
	return Adjudication{Answer: "迟到的人工答案"}, nil
}

type cancelModel struct {
	cancel  context.CancelFunc
	content string
}

func (m cancelModel) Chat(context.Context, llm.ChatRequest) (llm.ChatResponse, error) {
	m.cancel()
	return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: m.content}}, nil
}

type cancelTool struct {
	cancel context.CancelFunc
}

func (cancelTool) Name() string        { return "cancel" }
func (cancelTool) Description() string { return "cancel test" }
func (cancelTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (cancelTool) ReadOnly() bool { return true }
func (t cancelTool) Execute(context.Context, json.RawMessage) (any, error) {
	t.cancel()
	return map[string]bool{"ok": true}, nil
}

type errorPayloadTool struct {
	staticTool
}

func (errorPayloadTool) Execute(context.Context, json.RawMessage) (any, error) {
	return map[string]any{"error": nil}, nil
}
