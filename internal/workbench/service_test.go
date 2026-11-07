package workbench_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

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
	chunks := []rag.Chunk{{DocumentID: "cpu", Version: "v1", Section: "runbook", ChunkID: "cpu:v1:0000", TenantID: "tenant-a", Text: "CPU throttling 时先检查热点请求和限额。", Embedding: []float32{0.1}}}
	if err := repository.UpsertChunks(context.Background(), chunks); err != nil {
		t.Fatal(err)
	}
	knowledge := workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "先检查热点请求 [1]"}}}))
	service := newService(t, repository, knowledge, nil)
	run, approval, err := service.CreateRun(context.Background(), testActor(), store.KindKnowledgeQA, json.RawMessage(`{"query":"CPU 为什么告警","top_k":5}`), "request-1")
	if err != nil || approval != nil {
		t.Fatalf("CreateRun approval=%+v err=%v", approval, err)
	}
	if err := service.ExecuteRun(context.Background(), testActor(), run.ID); err != nil {
		t.Fatal(err)
	}
	final, err := service.GetRun(context.Background(), testActor(), run.ID)
	if err != nil || final.Status != store.StatusSucceeded || !strings.Contains(string(final.Output), "先检查热点请求") || !strings.Contains(string(final.Output), "cpu:v1:0000") {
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

func TestRunFailureAndRecovery(t *testing.T) {
	repository := memory.New()
	service := newService(t, repository, failingKnowledge{}, nil)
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
	service.Knowledge = workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: " insufficient "}}}))
	if err := service.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	recovered, _ := service.GetRun(context.Background(), testActor(), queued.ID)
	if recovered.Status != store.StatusSucceeded {
		t.Fatalf("recovered run = %+v", recovered)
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
}

type failingKnowledge struct{}

func (failingKnowledge) Ask(context.Context, string, int) (rag.Answer, error) {
	return rag.Answer{}, context.DeadlineExceeded
}

type fakeChanges struct {
	mu      sync.Mutex
	starts  int
	signals int
	status  changeworkflow.ExecutionStatus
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
	f.status.State = changeworkflow.StateSucceeded
	f.status.Result.RunID = runID
	f.status.Result.NewVersion = 2
	f.status.Result.Simulated = true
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
