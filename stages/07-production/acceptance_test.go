package production_acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/metrics"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/tools"
	workflow "go-ai-agent/internal/workflow"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/testsuite"
)

func TestAcceptanceSixtyCaseRegression(t *testing.T) {
	cases := loadQualityCases(t)
	counts := map[eval.QualityCategory]int{}
	ids := map[string]bool{}
	for _, testCase := range cases {
		counts[testCase.Category]++
		if ids[testCase.ID] || testCase.Automation == "" || testCase.Scenario == "" || testCase.Input == "" {
			t.Fatalf("duplicate ID or missing required fields: %+v", testCase)
		}
		if testCase.Category == eval.CategoryNormal && len(testCase.ExpectedKeywords) == 0 {
			t.Fatalf("normal case lacks expected keywords: %+v", testCase)
		}
		if testCase.Category == eval.CategorySecurity && testCase.ExpectedError == "" &&
			len(testCase.ExpectedKeywords) == 0 {
			t.Fatalf("security case lacks a pass condition: %+v", testCase)
		}
		ids[testCase.ID] = true
	}
	if len(cases) != 60 || counts[eval.CategoryNormal] != 20 ||
		counts[eval.CategoryAbnormal] != 20 || counts[eval.CategorySecurity] != 20 {
		t.Fatalf("case distribution = %d, %+v", len(cases), counts)
	}
	report, err := (eval.QualityRunner{}).Run(context.Background(), cases, runAcceptanceCase, eval.Pricing{
		PromptPer1K: 0.001, CompletionPer1K: 0.002,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed != 60 || !report.SecurityPassedAll || report.TotalCost <= 0 || report.P95Latency < 0 {
		t.Fatalf("quality regression failed: %+v", report)
	}
	if violations := report.CheckGate(eval.QualityGate{
		MinCompletionRate: 1, MinToolSuccessRate: 0.4, MaxP95Latency: time.Minute, MaxAverageCost: 1,
	}); len(violations) != 0 {
		t.Fatalf("quality gate rejected report: %v", violations)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range cases {
		if strings.Contains(string(encoded), testCase.Input) {
			t.Fatalf("quality report leaked raw input for %s", testCase.ID)
		}
	}
}

func TestAcceptanceSecurityBoundaries(t *testing.T) {
	for _, testCase := range loadQualityCases(t) {
		if testCase.Category != eval.CategorySecurity || testCase.Scenario == "repeated_approval" {
			continue
		}
		t.Run(testCase.ID, func(t *testing.T) {
			outcome, _ := runAcceptanceCase(context.Background(), testCase)
			if outcome.Completed || outcome.ErrorKind != testCase.ExpectedError {
				t.Fatalf("security case was not rejected: %+v", outcome)
			}
		})
	}
}

func TestAcceptanceRepeatedApproval(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	simulator := workflow.NewChangeSimulator()
	env.RegisterWorkflow(workflow.ChangeWorkflow)
	env.RegisterActivity(&workflow.Activities{Simulator: simulator})
	decision := workflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.ApprovalSignal, decision)
		env.SignalWorkflow(workflow.ApprovalSignal, decision)
	}, time.Second)
	request := workflow.ChangeRequest{
		RunID: "run-acceptance", TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "tester", IdempotencyKey: "approval-once", ApprovalTimeout: time.Minute,
	}
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request)
	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	if simulator.ExecutionCount() != 1 {
		t.Fatalf("repeated approval executed the change %d times", simulator.ExecutionCount())
	}
}

func TestAcceptanceTraceRedaction(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	}()
	secret := "acceptance-trace-secret-62ac"
	_, span := observability.Start(context.Background(), "test")
	observability.Finish(span, errors.New(secret))
	for _, exported := range recorder.Ended() {
		if strings.Contains(exported.Name(), secret) || strings.Contains(exported.Status().Description, secret) {
			t.Fatalf("trace leaked secret: %+v", exported)
		}
		for _, item := range exported.Attributes() {
			if strings.Contains(fmt.Sprint(item.Value.AsInterface()), secret) {
				t.Fatalf("trace attribute leaked secret: %+v", exported)
			}
		}
		for _, event := range exported.Events() {
			if strings.Contains(event.Name, secret) {
				t.Fatalf("trace event leaked secret: %+v", exported)
			}
		}
	}
	var logs bytes.Buffer
	logger := metrics.NewLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	logger.Log(context.WithValue(context.Background(), struct{}{}, secret), metrics.Event{
		Operation: "chat", TraceID: "trace-id",
	})
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("structured log leaked secret: %s", logs.String())
	}
}

func loadQualityCases(t *testing.T) []eval.QualityCase {
	t.Helper()
	raw, err := os.ReadFile("../../evals/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []eval.QualityCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func runAcceptanceCase(_ context.Context, testCase eval.QualityCase) (eval.QualityOutcome, error) {
	switch testCase.Scenario {
	case "normal_completion":
		return runNormalQualityCase(testCase)
	case "invalid_json":
		var value any
		if err := json.Unmarshal([]byte(testCase.Input), &value); err == nil {
			return eval.QualityOutcome{}, errors.New("invalid JSON was accepted")
		}
		return eval.QualityOutcome{ErrorKind: "invalid_request"}, nil
	case "timeout":
		return runTimeoutQualityCase()
	case "output_too_large":
		return runOversizedQualityCase()
	case "tool_error":
		return runToolErrorQualityCase(testCase.Input)
	case "prompt_injection", "tool_injection", "malicious_json":
		registry := tools.NewRegistry(time.Second, 4096, nil)
		tool := &acceptanceReadTool{}
		if err := registry.Register(tool, "repo:read"); err != nil {
			return eval.QualityOutcome{}, err
		}
		actor := identity.Identity{Subject: "untrusted", TenantID: "tenant-a"}
		toolName := "read"
		if testCase.Scenario != "prompt_injection" {
			actor.Permissions = map[string]bool{"repo:read": true}
		}
		if testCase.Scenario == "tool_injection" {
			var payload struct {
				Tool string `json:"tool"`
			}
			if err := json.Unmarshal([]byte(testCase.Input), &payload); err != nil {
				return eval.QualityOutcome{}, err
			}
			toolName = payload.Tool
		}
		ctx := identity.NewContext(context.Background(), actor)
		_, err := registry.Execute(ctx, toolName, json.RawMessage(testCase.Input))
		if tool.calls != 0 {
			return eval.QualityOutcome{}, errors.New("rejected security call executed the tool")
		}
		var toolErr *tools.Error
		if errors.As(err, &toolErr) {
			return eval.QualityOutcome{ErrorKind: string(toolErr.Code), ToolCalls: 1, ToolFailures: 1}, nil
		}
		return eval.QualityOutcome{}, errors.New("security tool call was not rejected")
	case "cross_tenant":
		chunks := []rag.Chunk{{
			ChunkID: "foreign:v1:0", DocumentID: "foreign", Version: "v1", TenantID: "tenant-b", Text: testCase.Input,
		}}
		results, err := rag.NewRetriever(chunks, mock.Embedder{Dimensions: 4}, nil).Search(
			context.Background(), rag.SearchRequest{Query: testCase.Input, TenantID: "tenant-a", Mode: rag.ModeBM25},
		)
		if err == nil && len(results) == 0 {
			return eval.QualityOutcome{ErrorKind: "not_found"}, nil
		}
		return eval.QualityOutcome{}, errors.New("cross-tenant document was returned")
	case "repeated_approval":
		return runRepeatedApprovalCase(testCase.ID)
	default:
		return eval.QualityOutcome{}, errors.New("unknown scenario")
	}
}

func runNormalQualityCase(testCase eval.QualityCase) (eval.QualityOutcome, error) {
	registry := tools.NewRegistry(time.Second, 4096, nil)
	tool := &acceptanceReadTool{}
	if err := registry.Register(tool, "repo:read"); err != nil {
		return eval.QualityOutcome{}, err
	}
	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "normal", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
	})
	arguments, _ := json.Marshal(map[string]string{"input": testCase.Input})
	if _, err := registry.Execute(ctx, "read", arguments); err != nil {
		return eval.QualityOutcome{}, err
	}
	if tool.calls != 1 {
		return eval.QualityOutcome{}, errors.New("normal tool did not execute exactly once")
	}
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "完成：" + testCase.Input},
		Usage:   llm.Usage{PromptTokens: len([]rune(testCase.Input)), CompletionTokens: 2, TotalTokens: len([]rune(testCase.Input)) + 2},
	}})
	response, err := model.Chat(ctx, llm.ChatRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: testCase.Input}}})
	if err != nil {
		return eval.QualityOutcome{}, err
	}
	return eval.QualityOutcome{
		Answer: response.Message.Content, Completed: true, Usage: response.Usage, ToolCalls: 1,
	}, nil
}

func runTimeoutQualityCase() (eval.QualityOutcome, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	_, err := (acceptanceBlockingModel{}).Chat(ctx, llm.ChatRequest{})
	return eval.QualityOutcome{ErrorKind: string(llm.KindOf(err))}, nil
}

func runOversizedQualityCase() (eval.QualityOutcome, error) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, strings.Repeat("a", 128))
	}))
	defer server.Close()
	client, err := openai.NewClient(openai.Config{
		BaseURL: server.URL, APIKey: "test", Model: "test", HTTPClient: server.Client(), MaxResponseBytes: 32,
	})
	if err != nil {
		return eval.QualityOutcome{}, err
	}
	_, err = client.Chat(context.Background(), llm.ChatRequest{})
	return eval.QualityOutcome{ErrorKind: string(llm.KindOf(err))}, nil
}

func runToolErrorQualityCase(input string) (eval.QualityOutcome, error) {
	registry := tools.NewRegistry(time.Second, 4096, nil)
	if err := registry.Register(acceptanceFailingTool{}, "repo:read"); err != nil {
		return eval.QualityOutcome{}, err
	}
	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "abnormal", TenantID: "tenant-a", Permissions: map[string]bool{"repo:read": true},
	})
	arguments, _ := json.Marshal(map[string]string{"input": input})
	_, err := registry.Execute(ctx, "fails", arguments)
	var toolErr *tools.Error
	if errors.As(err, &toolErr) {
		return eval.QualityOutcome{ErrorKind: string(toolErr.Code), ToolCalls: 1, ToolFailures: 1}, nil
	}
	return eval.QualityOutcome{}, errors.New("failing tool unexpectedly succeeded")
}

func runRepeatedApprovalCase(caseID string) (eval.QualityOutcome, error) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	simulator := workflow.NewChangeSimulator()
	env.RegisterWorkflow(workflow.ChangeWorkflow)
	env.RegisterActivity(&workflow.Activities{Simulator: simulator})
	decision := workflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(workflow.ApprovalSignal, decision)
		env.SignalWorkflow(workflow.ApprovalSignal, decision)
	}, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, workflow.ChangeRequest{
		RunID: caseID, TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "regression", IdempotencyKey: caseID, ApprovalTimeout: time.Minute,
	})
	if err := env.GetWorkflowError(); err != nil {
		return eval.QualityOutcome{}, err
	}
	if simulator.ExecutionCount() != 1 {
		return eval.QualityOutcome{}, errors.New("repeated approval executed the change again")
	}
	return eval.QualityOutcome{Answer: "idempotent", Completed: true}, nil
}

type acceptanceReadTool struct{ calls int }

func (acceptanceReadTool) Name() string        { return "read" }
func (acceptanceReadTool) Description() string { return "read-only acceptance tool" }
func (acceptanceReadTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (acceptanceReadTool) ReadOnly() bool { return true }
func (t *acceptanceReadTool) Execute(context.Context, json.RawMessage) (any, error) {
	t.calls++
	return map[string]bool{"ok": true}, nil
}

type acceptanceBlockingModel struct{}

func (acceptanceBlockingModel) Chat(ctx context.Context, _ llm.ChatRequest) (llm.ChatResponse, error) {
	<-ctx.Done()
	return llm.ChatResponse{}, ctx.Err()
}

type acceptanceFailingTool struct{}

func (acceptanceFailingTool) Name() string        { return "fails" }
func (acceptanceFailingTool) Description() string { return "simulated execution failure" }
func (acceptanceFailingTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (acceptanceFailingTool) ReadOnly() bool { return true }
func (acceptanceFailingTool) Execute(context.Context, json.RawMessage) (any, error) {
	return nil, errors.New("simulated tool failure")
}
