package workbench_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/store"
	"go-ai-agent/internal/store/memory"
	"go-ai-agent/internal/tools"
	"go-ai-agent/internal/workbench"
)

func TestRunsAPIIdentityValidationAndResult(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"kind":"knowledge_qa","input":{"query":"cpu"}}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("missing API key = %d", response.Code)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"kind":"knowledge_qa","input":{"query":"cpu","tenant_id":"tenant-b"}}`))
	request.Header.Set("X-API-Key", "requester-key")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("identity spoof = %d %s", response.Code, response.Body.String())
	}
	created := createAPIRun(t, handler, "knowledge_qa", `{"query":"cpu"}`, "requester-key")
	if created.Status != store.StatusSucceeded {
		t.Fatalf("created status = %s", created.Status)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/runs/"+created.ID, nil)
	request.Header.Set("X-API-Key", "other-key")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant read = %d", response.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/runs/"+created.ID+"/events", nil)
	request.Header.Set("X-API-Key", "other-key")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant events = %d", response.Code)
	}
}

func TestCreateRunIdempotencyKeyReplaysExistingRun(t *testing.T) {
	handler, repository, _ := newTestHTTPHandler(t)
	body := `{"kind":"knowledge_qa","input":{"query":"cpu"}}`
	response, first := postRun(t, handler, body, "requester-key", "idem-1")
	if response.Code != http.StatusAccepted {
		t.Fatalf("first create = %d %s", response.Code, response.Body.String())
	}
	response, second := postRun(t, handler, body, "requester-key", "idem-1")
	if response.Code != http.StatusAccepted || second.ID != first.ID {
		t.Fatalf("idempotent replay = %d %s (%q vs %q)", response.Code, response.Body.String(), first.ID, second.ID)
	}
	if second.Status != store.StatusSucceeded {
		t.Fatalf("replayed status = %s", second.Status)
	}
	response, _ = postRun(t, handler, `{"kind":"knowledge_qa","input":{"query":"disk"}}`, "requester-key", "idem-1")
	if response.Code != http.StatusConflict {
		t.Fatalf("conflicting replay = %d %s", response.Code, response.Body.String())
	}
	events, err := repository.ListEvents(context.Background(), "tenant-a", first.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("replay duplicated events: %d", len(events))
	}
}

func TestSSEHeartbeatAndClientDisconnect(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	created := createAPIRun(t, handler, "simulated_change", `{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`, "requester-key")
	completed := make(chan struct{})
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(completed)
		handler.ServeHTTP(w, r)
	})
	server := httptest.NewServer(wrapped)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/runs/"+created.ID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-API-Key", "requester-key")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	heartbeat := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == ": ping" {
				heartbeat <- true
				return
			}
		}
		heartbeat <- false
	}()
	select {
	case ok := <-heartbeat:
		if !ok {
			t.Fatal("SSE stream ended without heartbeat")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no SSE heartbeat received")
	}
	cancel()
	select {
	case <-completed:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE handler did not stop after client disconnect")
	}
}

func TestApprovalAPIRequiresApproverAndVersion(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	created := createAPIRun(t, handler, "simulated_change", `{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`, "requester-key")
	if created.ApprovalID == "" || created.Status != store.StatusWaitingApproval {
		t.Fatalf("change created = %+v", created)
	}
	response := decideAPI(t, handler, created.ApprovalID, "other-key", `{"approved":true,"expected_version":1}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant approval = %d", response.Code)
	}
	response = decideAPI(t, handler, created.ApprovalID, "requester-key", `{"approved":true,"expected_version":1}`)
	if response.Code != http.StatusForbidden {
		t.Fatalf("requester approval = %d", response.Code)
	}
	response = decideAPI(t, handler, created.ApprovalID, "approver-key", `{"approved":true,"expected_version":2}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("version conflict = %d", response.Code)
	}
	response = decideAPI(t, handler, created.ApprovalID, "approver-key", `{"approved":true,"expected_version":1}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "approved") {
		t.Fatalf("approval = %d %s", response.Code, response.Body.String())
	}
}

func TestSSEReplaysPersistedEventsAfterLastID(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	created := createAPIRun(t, handler, "knowledge_qa", `{"query":"cpu"}`, "requester-key")
	request := httptest.NewRequest(http.MethodGet, "/api/runs/"+created.ID+"/events", nil)
	request.Header.Set("X-API-Key", "requester-key")
	request.Header.Set("Last-Event-ID", "1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "id: 1\n") || !strings.Contains(response.Body.String(), "id: 2\n") || !strings.Contains(response.Body.String(), "id: 3\n") || !strings.Contains(response.Body.String(), "event: run.succeeded") {
		t.Fatalf("SSE replay = %d %s", response.Code, response.Body.String())
	}
}

func TestToolsCatalogAndRequestLimit(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	request := httptest.NewRequest(http.MethodGet, "/api/tools", nil)
	request.Header.Set("X-API-Key", "requester-key")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "query_prometheus") || strings.Contains(response.Body.String(), "execute") {
		t.Fatalf("tools catalog = %d %s", response.Code, response.Body.String())
	}
	body := []byte(`{"kind":"knowledge_qa","input":{"query":"` + string(bytes.Repeat([]byte("x"), 70<<10)) + `"}}`)
	request = httptest.NewRequest(http.MethodPost, "/api/runs", bytes.NewReader(body))
	request.Header.Set("X-API-Key", "requester-key")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body = %d", response.Code)
	}
}

type apiRun struct {
	ID         string          `json:"run_id"`
	Status     store.RunStatus `json:"status"`
	ApprovalID string          `json:"approval_id"`
}

func createAPIRun(t *testing.T, handler http.Handler, kind, input, key string) apiRun {
	t.Helper()
	body := `{"kind":` + strconv.Quote(kind) + `,"input":` + input + `}`
	response, run := postRun(t, handler, body, key, "api-"+key+"-"+kind)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create run = %d %s", response.Code, response.Body.String())
	}
	return run
}

func postRun(t *testing.T, handler http.Handler, body, key, idempotencyKey string) (*httptest.ResponseRecorder, apiRun) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(body))
	request.Header.Set("X-API-Key", key)
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var run apiRun
	if response.Code == http.StatusAccepted {
		if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
			t.Fatal(err)
		}
	}
	return response, run
}

func decideAPI(t *testing.T, handler http.Handler, approvalID, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/approvals/"+approvalID+"/decision", strings.NewReader(body))
	request.Header.Set("X-API-Key", key)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func newTestHTTPHandler(t *testing.T) (http.Handler, *memory.Store, *workbench.Service) {
	t.Helper()
	repository := memory.New()
	service, err := workbench.NewService(workbench.ServiceConfig{
		Repository: repository, Knowledge: workbench.NewKnowledgeService(repository, mock.Embedder{}, mock.DefaultChatModel()),
		Changes: workbench.NewOfflineChanges(), PollInterval: time.Millisecond,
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
	keys := map[string]identity.Identity{
		"requester-key": testActor(),
		"approver-key":  {Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}},
		"other-key":     {Subject: "bob", TenantID: "tenant-b", Permissions: map[string]bool{"knowledge:query": true}},
	}
	handler, err := workbench.NewHTTPHandler(workbench.HTTPConfig{
		Service: service, Registry: registry, APIKeys: keys,
		HeartbeatInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, repository, service
}
