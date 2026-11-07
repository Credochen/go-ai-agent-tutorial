package workbench_acceptance_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/store"
	"go-ai-agent/internal/store/memory"
	"go-ai-agent/internal/tools"
	"go-ai-agent/internal/workbench"
	changeworkflow "go-ai-agent/internal/workflow"
)

func TestAcceptanceKnowledgePath(t *testing.T) {
	env := newAcceptanceEnv(t)
	run, _, err := env.service.CreateRun(context.Background(), env.requester, store.KindKnowledgeQA, json.RawMessage(`{"query":"CPU throttling 怎么处理","top_k":5}`), "accept-knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.service.ExecuteRun(context.Background(), env.requester, run.ID); err != nil {
		t.Fatal(err)
	}
	final, err := env.service.GetRun(context.Background(), env.requester, run.ID)
	if err != nil || final.Status != store.StatusSucceeded {
		t.Fatalf("knowledge final = %+v, %v", final, err)
	}
	if !strings.Contains(string(final.Output), `"document_id":"cpu"`) {
		t.Fatalf("knowledge citation missing: %s", final.Output)
	}
}

func TestAcceptanceDiagnosisPath(t *testing.T) {
	env := newAcceptanceEnv(t)
	run, approval, err := env.service.CreateRun(context.Background(), env.requester, store.KindOpsDiagnosis, json.RawMessage(`{"scenario":"cpu"}`), "accept-diagnosis")
	if err != nil || approval != nil {
		t.Fatalf("diagnosis create approval=%+v err=%v", approval, err)
	}
	if err := env.service.ExecuteRun(context.Background(), env.requester, run.ID); err != nil {
		t.Fatal(err)
	}
	final, _ := env.service.GetRun(context.Background(), env.requester, run.ID)
	if final.Status != store.StatusSucceeded || env.changes.startsCount() != 0 {
		t.Fatalf("diagnosis final=%+v workflow starts=%d", final, env.changes.startsCount())
	}
	for _, name := range []string{"query_prometheus", "search_logs", "get_deployment_status", "simulated"} {
		if !strings.Contains(string(final.Output), name) {
			t.Fatalf("diagnosis output missing %s: %s", name, final.Output)
		}
	}
}

func TestAcceptanceChangePathApprovesExactlyOnce(t *testing.T) {
	env := newAcceptanceEnv(t)
	run, approval, err := env.service.CreateRun(context.Background(), env.requester, store.KindSimulatedChange, json.RawMessage(`{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`), "accept-change")
	if err != nil || approval == nil || run.Status != store.StatusWaitingApproval {
		t.Fatalf("change create run=%+v approval=%+v err=%v", run, approval, err)
	}
	if _, err := env.service.DecideApproval(context.Background(), env.requester, approval.ID, true); err == nil {
		t.Fatal("requester must not approve")
	}
	if _, err := env.service.DecideApproval(context.Background(), env.approver, approval.ID, true); err != nil {
		t.Fatal(err)
	}
	final, _ := env.service.GetRun(context.Background(), env.approver, run.ID)
	if !strings.Contains(string(final.Output), `"new_version":2`) || !strings.Contains(string(final.Output), `"simulated":true`) {
		t.Fatalf("change result = %s", final.Output)
	}
	if _, err := env.service.DecideApproval(context.Background(), env.approver, approval.ID, true); err != nil {
		t.Fatalf("repeated approval = %v", err)
	}
	if signals := env.changes.signalsCount(); signals != 1 {
		t.Fatalf("repeated approval re-signaled workflow: signals=%d", signals)
	}
}

func TestAcceptanceSSEReplayAndRecovery(t *testing.T) {
	env := newAcceptanceEnv(t)
	run, _, err := env.service.CreateRun(context.Background(), env.requester, store.KindKnowledgeQA, json.RawMessage(`{"query":"CPU throttling 怎么处理"}`), "accept-sse")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.service.ExecuteRun(context.Background(), env.requester, run.ID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runs/"+run.ID+"/events", nil)
	request.Header.Set("X-API-Key", "accept-requester")
	request.Header.Set("Last-Event-ID", "1")
	response := httptest.NewRecorder()
	env.handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "id: 3\n") || !strings.Contains(response.Body.String(), "event: run.succeeded") {
		t.Fatalf("SSE replay = %d %s", response.Code, response.Body.String())
	}

	pending, _, err := env.service.CreateRun(context.Background(), env.requester, store.KindKnowledgeQA, json.RawMessage(`{"query":"磁盘告警"}`), "accept-recover")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.service.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	recovered, _ := env.service.GetRun(context.Background(), env.requester, pending.ID)
	if recovered.Status != store.StatusSucceeded {
		t.Fatalf("recovered run = %s", recovered.Status)
	}
}

func TestAcceptanceTenantIsolation(t *testing.T) {
	env := newAcceptanceEnv(t)
	run, _, err := env.service.CreateRun(context.Background(), env.requester, store.KindKnowledgeQA, json.RawMessage(`{"query":"CPU throttling"}`), "accept-isolate")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.service.ExecuteRun(context.Background(), env.requester, run.ID); err != nil {
		t.Fatal(err)
	}
	outsider := identity.Identity{Subject: "mallory", TenantID: "tenant-x", Permissions: map[string]bool{"knowledge:query": true}}
	if _, err := env.service.GetRun(context.Background(), outsider, run.ID); err == nil {
		t.Fatal("outsider read the run of another tenant")
	}
	events, err := env.repository.ListEvents(context.Background(), "tenant-x", run.ID, 0, 10)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("outsider listed run events: %+v, %v", events, err)
	}
}

type acceptanceEnv struct {
	repository *memory.Store
	service    *workbench.Service
	handler    http.Handler
	changes    *countingChanges
	requester  identity.Identity
	approver   identity.Identity
}

func newAcceptanceEnv(t *testing.T) *acceptanceEnv {
	t.Helper()
	repository := memory.New()
	knowledge := workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.DefaultChatModel())
	if err := knowledge.Ingest(context.Background(), []rag.Document{
		{ID: "cpu", Version: "v1", TenantID: "tenant-a", Title: "CPU 手册", Content: "# runbook\nCPU throttling 时先检查热点请求和 CPU 限额。"},
	}); err != nil {
		t.Fatal(err)
	}
	changes := &countingChanges{inner: workbench.NewOfflineChanges()}
	requester := identity.Identity{Subject: "alice", TenantID: "tenant-a", Permissions: map[string]bool{"knowledge:query": true, "ops:read": true, "change:request": true}}
	approver := identity.Identity{Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}}
	service, err := workbench.NewService(workbench.ServiceConfig{
		Repository: repository, Knowledge: knowledge,
		Diagnostics: workbench.NewDiagnosticsService(simulators.OpsDemoModel("cpu")),
		Changes:     changes,
		ResolveActor: func(_ context.Context, tenantID, subject string) (identity.Identity, error) {
			return identity.Identity{Subject: subject, TenantID: tenantID, Permissions: map[string]bool{
				"knowledge:query": true, "ops:read": true, "change:request": true,
			}}, nil
		},
		PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry(time.Second, 4096, nil)
	for _, tool := range simulators.OpsTools() {
		if err := registry.Register(tool, simulators.PermissionOpsRead); err != nil {
			t.Fatal(err)
		}
	}
	handler, err := workbench.NewHTTPHandler(workbench.HTTPConfig{
		Service: service, Registry: registry,
		APIKeys: map[string]identity.Identity{
			"accept-requester": requester,
			"accept-approver":  approver,
		},
		PollInterval: time.Millisecond, HeartbeatInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &acceptanceEnv{repository: repository, service: service, handler: handler, changes: changes, requester: requester, approver: approver}
}

type countingChanges struct {
	inner   workbench.ChangeClient
	starts  int
	signals int
}

func (c *countingChanges) Start(ctx context.Context, request changeworkflow.ChangeRequest) error {
	c.starts++
	return c.inner.Start(ctx, request)
}

func (c *countingChanges) State(ctx context.Context, runID string) (changeworkflow.ExecutionStatus, error) {
	return c.inner.State(ctx, runID)
}

func (c *countingChanges) Signal(ctx context.Context, runID string, decision changeworkflow.ApprovalDecision) error {
	c.signals++
	return c.inner.Signal(ctx, runID, decision)
}

func (c *countingChanges) startsCount() int  { return c.starts }
func (c *countingChanges) signalsCount() int { return c.signals }
