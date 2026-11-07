package workbench_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/store"
	"go-ai-agent/internal/store/memory"
	"go-ai-agent/internal/workbench"
	changeworkflow "go-ai-agent/internal/workflow"
)

func TestKnowledgeRunPersistsAnswerCitationAndEvents(t *testing.T) {
	repository := memory.New()
	knowledge := workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "先检查热点请求 [1]"}}}))
	if err := knowledge.Ingest(context.Background(), []rag.Document{{ID: "cpu", Version: "v1", TenantID: "tenant-a", Title: "CPU 手册", Content: "# runbook\nCPU throttling 时先检查热点请求和限额。"}}); err != nil {
		t.Fatal(err)
	}
	service := newService(t, repository, knowledge, nil)
	run, approval, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"CPU 为什么告警","top_k":5}`), "request-1")
	if err != nil || approval != nil {
		t.Fatalf("CreateRun approval=%+v err=%v", approval, err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); err != nil {
		t.Fatal(err)
	}
	final, err := service.GetRun(context.Background(), testActor(), run.ID)
	if err != nil || final.Status != store.StatusSucceeded || len(final.Steps) != 1 || !strings.Contains(string(final.Output), "先检查热点请求") || !strings.Contains(string(final.Output), "cpu:v1:0000") {
		t.Fatalf("final run = %+v, %v", final, err)
	}
	events, _ := repository.ListEvents(context.Background(), run.TenantID, run.ID, 0, 10)
	if len(events) != 3 || events[2].Type != "run.succeeded" {
		t.Fatalf("events = %+v", events)
	}
}

func TestDiagnosisUsesReadOnlyEvidenceWithoutApproval(t *testing.T) {
	repository := memory.New()
	changes := &fakeChanges{}
	service := newService(t, repository, nil, changes)
	service.Diagnostics = workbench.NewDiagnosticsService(simulators.OpsDemoModel("cpu"))
	run, approval, err := service.CreateRun(context.Background(), testActor(), store.KindOpsDiagnosis, json.RawMessage(`{"scenario":"cpu"}`), "request-2")
	if err != nil || approval != nil {
		t.Fatalf("CreateRun approval=%+v err=%v", approval, err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); err != nil {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if final.Status != store.StatusSucceeded || changes.starts != 0 {
		t.Fatalf("diagnosis final=%+v workflow starts=%d", final, changes.starts)
	}
	for _, name := range []string{"query_prometheus", "search_logs", "get_deployment_status", "simulated"} {
		if !strings.Contains(string(final.Output), name) {
			t.Fatalf("diagnosis output missing %s: %s", name, final.Output)
		}
	}
}

func TestChangeRunRequiresApprovalAndSyncsWorkflow(t *testing.T) {
	repository := memory.New()
	changes := &fakeChanges{}
	service := newService(t, repository, nil, changes)
	run, approval, err := service.CreateRun(context.Background(), testActor(), store.KindSimulatedChange, json.RawMessage(`{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`), "request-3")
	if err != nil || approval == nil || run.Status != store.StatusWaitingApproval || changes.starts != 1 {
		t.Fatalf("CreateRun run=%+v approval=%+v starts=%d err=%v", run, approval, changes.starts, err)
	}
	approver := identity.Identity{Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}}
	if _, err := service.DecideApproval(context.Background(), testActor(), approval.ID, true); !errors.Is(err, identity.ErrPermissionDenied) {
		t.Fatalf("requester approval = %v", err)
	}
	if _, err := service.DecideApproval(context.Background(), approver, approval.ID, true); err != nil {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), approver, run.ID)
	if final.Status != store.StatusSucceeded || !strings.Contains(string(final.Output), `"new_version":2`) || !strings.Contains(string(final.Output), `"simulated":true`) || changes.signals != 1 {
		t.Fatalf("change final=%+v signals=%d", final, changes.signals)
	}
	if _, err := service.DecideApproval(context.Background(), approver, approval.ID, true); err != nil || changes.signals != 1 {
		t.Fatalf("repeated approval signals=%d err=%v", changes.signals, err)
	}
}

func TestChangeWaitsForWorkflowTerminal(t *testing.T) {
	repository := memory.New()
	changes := &fakeChanges{transitionAfter: 3}
	service := newService(t, repository, nil, changes)
	service.PollInterval = time.Millisecond
	run, approval, err := service.CreateRun(context.Background(), testActor(), store.KindSimulatedChange, json.RawMessage(`{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`), "request-wait")
	if err != nil {
		t.Fatal(err)
	}
	approver := identity.Identity{Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}}
	if _, err := service.DecideApproval(context.Background(), approver, approval.ID, true); err != nil {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), approver, run.ID)
	if final.Status != store.StatusSucceeded || changes.executions != 1 {
		t.Fatalf("change did not reach terminal exactly once: %+v executions=%d", final, changes.executions)
	}
	if _, err := service.DecideApproval(context.Background(), approver, approval.ID, true); err != nil || changes.executions != 1 {
		t.Fatalf("repeat executed change: executions=%d err=%v", changes.executions, err)
	}
}

func TestRecoverySynchronizesExistingWorkflow(t *testing.T) {
	repository := memory.New()
	changes := &fakeChanges{}
	service := newService(t, repository, nil, changes)
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindSimulatedChange, json.RawMessage(`{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`), "request-workflow-recovery")
	if err != nil {
		t.Fatal(err)
	}
	changes.mu.Lock()
	changes.status.State = changeworkflow.StateSucceeded
	changes.status.Result.NewVersion = 2
	changes.status.Result.Simulated = true
	changes.mu.Unlock()
	if err := service.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if final.Status != store.StatusSucceeded || changes.starts != 1 {
		t.Fatalf("workflow recovery final=%+v starts=%d", final, changes.starts)
	}
}

func TestDiagnosisPersistsToolFailureAndUsage(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, nil, nil)
	model := mock.NewChatModel(
		mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "query_prometheus", Arguments: `{"scenario":"tool-error"}`}}}},
			Usage:   llm.Usage{PromptTokens: 1, TotalTokens: 1},
		}},
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "工具证据不足"}, Usage: llm.Usage{CompletionTokens: 2, TotalTokens: 2}}},
	)
	service.Diagnostics = workbench.NewDiagnosticsService(model)
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindOpsDiagnosis, json.RawMessage(`{"scenario":"cpu"}`), "request-tool-error")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); err != nil {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if len(final.Steps) != 1 || final.Steps[0].Status != "failed" || final.Steps[0].ErrorKind != "execution" || final.Usage.TotalTokens != 3 {
		t.Fatalf("tool failure steps=%+v usage=%+v", final.Steps, final.Usage)
	}
}

func TestFailedDiagnosisRetainsPartialEvidenceAndUsage(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, nil, nil)
	model := mock.NewChatModel(
		mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "call-1", Type: "function", Function: llm.FunctionCall{Name: "query_prometheus", Arguments: `{"scenario":"cpu"}`}}}},
			Usage:   llm.Usage{PromptTokens: 2, TotalTokens: 2},
		}},
		mock.ChatStep{Err: &llm.Error{Kind: llm.ErrorTimeout, Err: context.DeadlineExceeded}},
	)
	service.Diagnostics = workbench.NewDiagnosticsService(model)
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindOpsDiagnosis, json.RawMessage(`{"scenario":"cpu"}`), "request-partial")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); err == nil {
		t.Fatal("expected model failure")
	}
	final, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if final.Status != store.StatusFailed || len(final.Steps) != 1 || final.Usage.TotalTokens != 2 || len(final.Steps[0].Evidence) == 0 {
		t.Fatalf("partial diagnosis evidence lost: %+v", final)
	}
}

func TestRunFailureAndRecovery(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, failingKnowledge{err: context.DeadlineExceeded}, nil)
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu"}`), "request-4")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ExecuteRun = %v", err)
	}
	failed, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if failed.Status != store.StatusFailed || failed.FailureKind != "timeout" {
		t.Fatalf("failed run = %+v", failed)
	}
	queued, _, _ := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu"}`), "request-5")
	queued.Status = store.StatusRunning
	if _, err := repository.SaveRun(context.Background(), &queued, 1, store.Event{Type: "run.started"}); err != nil {
		t.Fatal(err)
	}
	service.Knowledge = workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: " insufficient "}}}))
	if err := service.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	recovered, _ := service.GetRun(context.Background(), testActor(), queued.ID)
	if recovered.Status != store.StatusSucceeded {
		t.Fatalf("recovered run = %+v", recovered)
	}
}

func TestCanceledRunPersistsStableFailure(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, nil, nil)
	service.Repository = contextCheckingRepository{Store: repository}
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu"}`), "request-cancel")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	service.Knowledge = cancelKnowledge{cancel: cancel}
	if err := service.ExecuteRun(ctx, testActor(), run.ID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	final, _ := service.GetRun(context.Background(), testActor(), run.ID)
	if final.Status != store.StatusFailed || final.FailureKind != "canceled" {
		t.Fatalf("canceled run = %+v", final)
	}
}

func TestRecoveryProcessesAllPages(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.DefaultChatModel()), nil)
	for index := 0; index < 101; index++ {
		key := fmt.Sprintf("bulk-%d", index)
		if _, _, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu"}`), key); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	active, err := repository.ListActive(context.Background(), 0, 200)
	if err != nil || len(active) != 0 {
		t.Fatalf("active after recovery = %d, %v", len(active), err)
	}
}

func TestCreateRunRejectsUnknownFieldsAndPermissions(t *testing.T) {
	service := newService(t, memory.New(), nil, nil)
	if _, _, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu","tenant_id":"tenant-b"}`), "request-6"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown identity field = %v", err)
	}
	actor := testActor()
	actor.Permissions = nil
	if _, _, err := service.CreateRun(context.Background(), actor, store.KindOpsDiagnosis, json.RawMessage(`{"scenario":"cpu"}`), "request-7"); !errors.Is(err, identity.ErrPermissionDenied) {
		t.Fatalf("missing permission = %v", err)
	}
	run, _, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"cpu"}`), "request-8")
	if err != nil {
		t.Fatal(err)
	}
	other := testActor()
	other.TenantID = "tenant-b"
	if _, err := service.GetRun(context.Background(), other, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant GetRun = %v", err)
	}
}

type cancelKnowledge struct{ cancel context.CancelFunc }

func (k cancelKnowledge) Ask(context.Context, string, int) (rag.Answer, error) {
	k.cancel()
	return rag.Answer{}, context.Canceled
}

type contextCheckingRepository struct{ *memory.Store }

func (r contextCheckingRepository) SaveRun(ctx context.Context, run *store.Run, version uint64, event store.Event) (store.Event, error) {
	if err := ctx.Err(); err != nil {
		return store.Event{}, err
	}
	return r.Store.SaveRun(ctx, run, version, event)
}

type failingKnowledge struct{ err error }

func (f failingKnowledge) Ask(context.Context, string, int) (rag.Answer, error) {
	return rag.Answer{}, f.err
}

type fakeChanges struct {
	mu              sync.Mutex
	starts          int
	signals         int
	stateCalls      int
	transitionAfter int
	executions      int
	status          changeworkflow.ExecutionStatus
}

func (f *fakeChanges) Start(_ context.Context, request changeworkflow.ChangeRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	f.status = changeworkflow.ExecutionStatus{State: changeworkflow.StateWaitingApproval, Result: changeworkflow.ChangeResult{RunID: request.RunID, TenantID: request.TenantID, ResourceID: request.ResourceID, OldVersion: 1}}
	return nil
}

func (f *fakeChanges) State(context.Context, string) (changeworkflow.ExecutionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status.State == changeworkflow.StateExecuting {
		f.stateCalls++
		if f.stateCalls >= f.transitionAfter {
			f.status.State = changeworkflow.StateSucceeded
			f.status.Result.NewVersion = 2
			f.status.Result.Simulated = true
			f.executions++
		}
	}
	return f.status, nil
}

func (f *fakeChanges) Signal(_ context.Context, runID string, decision changeworkflow.ApprovalDecision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals++
	if f.status.State != changeworkflow.StateWaitingApproval {
		return nil
	}
	if !decision.Approved {
		f.status.State = changeworkflow.StateRejected
		return nil
	}
	f.status.Result.RunID = runID
	if f.transitionAfter > 0 {
		f.status.State = changeworkflow.StateExecuting
		f.stateCalls = 0
		return nil
	}
	f.status.State = changeworkflow.StateSucceeded
	f.status.Result.NewVersion = 2
	f.status.Result.Simulated = true
	f.executions++
	return nil
}

func newService(t *testing.T, repository *memory.Store, knowledge workbench.KnowledgeEngine, changes workbench.ChangeClient) *workbench.Service {
	t.Helper()
	if changes == nil {
		changes = &fakeChanges{}
	}
	service, err := workbench.NewService(workbench.ServiceConfig{
		Repository: repository, Knowledge: knowledge, Changes: changes,
		ResolveActor: func(_ context.Context, tenantID, userID string) (identity.Identity, error) {
			actor := testActor()
			actor.TenantID, actor.Subject = tenantID, userID
			return actor, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func testActor() identity.Identity {
	return identity.Identity{Subject: "alice", TenantID: "tenant-a", Permissions: map[string]bool{"knowledge:query": true, "ops:read": true, "change:request": true}}
}
