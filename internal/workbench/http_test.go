package workbench_test

import (
	"bytes"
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
}

func TestApprovalAPIRequiresApproverAndVersion(t *testing.T) {
	handler, _, _ := newTestHTTPHandler(t)
	created := createAPIRun(t, handler, "simulated_change", `{"resource_id":"pod/api","action":"restart-pod","expected_version":1}`, "requester-key")
	if created.ApprovalID == "" || created.Status != store.StatusWaitingApproval {
		t.Fatalf("change created = %+v", created)
	}
	response := decideAPI(t, handler, created.ApprovalID, "requester-key", `{"approved":true,"expected_version":1}`)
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
	request := httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(body))
	request.Header.Set("X-API-Key", key)
	request.Header.Set("Idempotency-Key", "api-"+key+"-"+kind)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create run = %d %s", response.Code, response.Body.String())
	}
	var run apiRun
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	return run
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
	handler, err := workbench.NewHTTPHandler(workbench.HTTPConfig{Service: service, Registry: registry, APIKeys: keys})
	if err != nil {
		t.Fatal(err)
	}
	return handler, repository, service
}
