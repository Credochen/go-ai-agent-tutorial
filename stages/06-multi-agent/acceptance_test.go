package multiagent_acceptance_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/multiagent"
	"go-ai-agent/internal/tools"
)

func TestAcceptanceStructuredHandoff(t *testing.T) {
	first := acceptanceExpert(t, "analyst", `{
		"status":"handoff","evidence":[{"claim":"impact","value":"session","source":"repo"}],
		"confidence":0.8,"artifacts":["impact.json"],"next_action":"设计测试","next_expert":"tester"
	}`)
	second := acceptanceExpert(t, "tester", `{
		"status":"completed","evidence":[{"claim":"impact","value":"session","source":"repo"}],
		"confidence":0.9,"artifacts":["test-matrix.json"],"next_action":"归档","answer":"测试完成"
	}`)
	router, err := multiagent.NewRouter(multiagent.RouterConfig{
		Experts: []string{"analyst", "tester"}, Fallback: "analyst",
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := multiagent.NewSupervisor(multiagent.SupervisorConfig{
		Experts: []*multiagent.Expert{first, second}, Router: router,
		Budget: multiagent.Budget{MaxTokens: 100, MaxSteps: 4, MaxDuration: time.Second, MaxHandoffs: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Run(context.Background(), multiagent.Task{ID: "acceptance", Input: "分析并测试"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != multiagent.StatusCompleted || result.HandoffCount != 1 || len(result.Handoffs) != 2 {
		t.Fatalf("collaboration failed: %+v", result)
	}
	handoff := result.Handoffs[0]
	if handoff.Status == "" || handoff.Evidence == nil || handoff.Artifacts == nil || handoff.NextAction == "" {
		t.Fatalf("required handoff fields missing: %+v", handoff)
	}
	if handoff.Confidence != 0.8 || handoff.Agent != "analyst" {
		t.Fatalf("confidence or trusted attribution mismatch: %+v", handoff)
	}
}

func TestAcceptanceConflictNeedsHuman(t *testing.T) {
	first := acceptanceExpert(t, "analyst", `{
		"status":"handoff","evidence":[{"claim":"rollback","value":"yes","source":"analysis"}],
		"confidence":0.7,"artifacts":[],"next_action":"复核","next_expert":"reviewer"
	}`)
	second := acceptanceExpert(t, "reviewer", `{
		"status":"completed","evidence":[{"claim":"rollback","value":"no","source":"review"}],
		"confidence":0.7,"artifacts":[],"next_action":"人工裁决","answer":"无需回滚"
	}`)
	router, err := multiagent.NewRouter(multiagent.RouterConfig{
		Experts: []string{"analyst", "reviewer"}, Fallback: "analyst",
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := multiagent.NewSupervisor(multiagent.SupervisorConfig{
		Experts: []*multiagent.Expert{first, second}, Router: router,
		Budget: multiagent.Budget{MaxDuration: time.Second, MaxHandoffs: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Run(context.Background(), multiagent.Task{ID: "conflict", Input: "审查冲突"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != multiagent.StatusNeedsHuman || len(result.Conflicts) != 1 {
		t.Fatalf("conflict was silently overwritten: %+v", result)
	}
}

func TestAcceptanceEvaluationDataset(t *testing.T) {
	raw, err := os.ReadFile("testdata/tasks.json")
	if err != nil {
		t.Fatal(err)
	}
	var tasks []eval.AgentTask
	if err := json.Unmarshal(raw, &tasks); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 30 {
		t.Fatalf("got %d tasks, want 30", len(tasks))
	}
	singleIDs := []string{}
	multiIDs := []string{}
	single := func(_ context.Context, task eval.AgentTask) (eval.AgentOutcome, error) {
		singleIDs = append(singleIDs, task.ID)
		time.Sleep(time.Millisecond)
		answer := strings.Join(task.ExpectedKeywords, " ")
		if strings.HasPrefix(task.ID, "mixed-") {
			answer = task.ExpectedKeywords[0]
		}
		return eval.AgentOutcome{
			Answer: answer, Completed: true,
			Usage: llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3}, ToolCalls: 1,
		}, nil
	}
	multi := func(_ context.Context, task eval.AgentTask) (eval.AgentOutcome, error) {
		multiIDs = append(multiIDs, task.ID)
		time.Sleep(time.Millisecond)
		return eval.AgentOutcome{
			Answer: strings.Join(task.ExpectedKeywords, " "), Completed: true,
			Usage: llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3}, ToolCalls: 1,
		}, nil
	}
	report, err := (eval.Runner{}).Compare(context.Background(), tasks, single, multi)
	if err != nil {
		t.Fatal(err)
	}
	if report.Single.Completed != 25 || report.Multi.Completed != 30 {
		t.Fatalf("unexpected A/B completion: %+v %+v", report.Single, report.Multi)
	}
	if !reflect.DeepEqual(singleIDs, multiIDs) {
		t.Fatal("single and multi-agent received different task sets")
	}
	if report.Single.TokenUsage.TotalTokens != 90 || report.Multi.TokenUsage.TotalTokens != 90 {
		t.Fatalf("token metrics missing: %+v %+v", report.Single, report.Multi)
	}
	if report.Single.P95Latency <= 0 || report.Multi.P95Latency <= 0 {
		t.Fatalf("P95 latency missing: %+v %+v", report.Single, report.Multi)
	}
}

func TestAcceptanceRouterPrefersRules(t *testing.T) {
	classifier := &acceptanceClassifier{classification: multiagent.Classification{Expert: "reviewer"}}
	router, err := multiagent.NewRouter(multiagent.RouterConfig{
		Experts: []string{"analyst", "reviewer"}, Classifier: classifier,
		Rules: []multiagent.Rule{{Expert: "analyst", Keywords: []string{"需求"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	decision, err := router.Route(context.Background(), "分析需求")
	if err != nil {
		t.Fatal(err)
	}
	if decision.Expert != "analyst" || decision.Source != multiagent.RouteByRule || classifier.calls != 0 {
		t.Fatalf("deterministic rule did not take priority: %+v", decision)
	}
}

func TestAcceptanceHandoffLimit(t *testing.T) {
	first := acceptanceExpert(t, "first", `{
		"status":"handoff","evidence":[],"confidence":0.8,"artifacts":[],
		"next_action":"继续","next_expert":"second"
	}`)
	second := acceptanceExpert(t, "second", `{
		"status":"handoff","evidence":[],"confidence":0.8,"artifacts":[],
		"next_action":"继续","next_expert":"third"
	}`)
	third := acceptanceExpert(t, "third", `{
		"status":"completed","evidence":[],"confidence":0.8,"artifacts":[],
		"next_action":"归档","answer":"不应到达"
	}`)
	router, err := multiagent.NewRouter(multiagent.RouterConfig{
		Experts: []string{"first", "second", "third"}, Fallback: "first",
	})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := multiagent.NewSupervisor(multiagent.SupervisorConfig{
		Experts: []*multiagent.Expert{first, second, third}, Router: router,
		Budget: multiagent.Budget{MaxDuration: time.Second, MaxHandoffs: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := supervisor.Run(context.Background(), multiagent.Task{ID: "limit", Input: "连续交接"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != multiagent.StatusHandoffLimit || result.HandoffCount != 1 {
		t.Fatalf("handoff limit missing: %+v", result)
	}
}

func TestAcceptanceExpertToolIsolation(t *testing.T) {
	registry := tools.NewRegistry(0, 0, nil)
	if err := registry.Register(allowedTool{}, "repo:read"); err != nil {
		t.Fatal(err)
	}
	model := mock.NewChatModel(
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
				ID: "forbidden-call", Type: "function",
				Function: llm.FunctionCall{Name: "forbidden", Arguments: `{}`},
			}},
		}}},
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{
			Role: llm.RoleAssistant, Content: `{
				"status":"completed","evidence":[],"confidence":0.9,"artifacts":[],
				"next_action":"记录失败","answer":"越权工具未执行"
			}`,
		}}},
	)
	expert, err := multiagent.NewExpert(multiagent.ExpertConfig{
		Name: "analyst", SystemPrompt: "只读分析", Model: model, Registry: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	router, err := multiagent.NewRouter(multiagent.RouterConfig{Experts: []string{"analyst"}, Fallback: "analyst"})
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := multiagent.NewSupervisor(multiagent.SupervisorConfig{
		Experts: []*multiagent.Expert{expert}, Router: router,
		Budget: multiagent.Budget{MaxDuration: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "acceptance", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
	})
	result, err := supervisor.Run(ctx, multiagent.Task{ID: "isolation", Input: "尝试越权工具"})
	if err != nil {
		t.Fatal(err)
	}
	if result.ToolFailures != 1 {
		t.Fatalf("unregistered tool was not rejected: %+v", result)
	}
	requests := model.Requests()
	if len(requests) == 0 || len(requests[0].Tools) != 1 || requests[0].Tools[0].Function.Name != "allowed" {
		t.Fatalf("expert tool subset leaked: %+v", requests)
	}
}

func acceptanceExpert(t *testing.T, name, answer string) *multiagent.Expert {
	t.Helper()
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: answer},
		Usage:   llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3},
	}})
	expert, err := multiagent.NewExpert(multiagent.ExpertConfig{
		Name: name, SystemPrompt: name, Model: model, ModelName: "mock-model",
		Registry: tools.NewRegistry(0, 0, nil), Budget: structBudget(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return expert
}

func structBudget() (budget agent.Budget) {
	return agent.Budget{MaxSteps: 2, MaxTokens: 20, MaxDuration: time.Second}
}

type acceptanceClassifier struct {
	classification multiagent.Classification
	calls          int
}

func (c *acceptanceClassifier) Classify(
	context.Context,
	string,
	[]string,
) (multiagent.Classification, error) {
	c.calls++
	return c.classification, nil
}

type allowedTool struct{}

func (allowedTool) Name() string        { return "allowed" }
func (allowedTool) Description() string { return "allowed read-only test tool" }
func (allowedTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (allowedTool) ReadOnly() bool { return true }
func (allowedTool) Execute(context.Context, json.RawMessage) (any, error) {
	return map[string]bool{"ok": true}, nil
}
