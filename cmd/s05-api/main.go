package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"go-ai-agent/internal/session"
	changeworkflow "go-ai-agent/internal/workflow"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
)

type api struct{ temporal client.Client }

func main() {
	temporalClient, err := client.Dial(client.Options{HostPort: getenv("TEMPORAL_ADDRESS", "127.0.0.1:7233")})
	if err != nil {
		log.Fatal(err)
	}
	defer temporalClient.Close()
	handler := &api{temporal: temporalClient}
	server := &http.Server{Addr: getenv("HTTP_ADDR", ":8082"), Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("change API listening on %s", server.Addr)
	log.Fatal(server.ListenAndServe())
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/changes":
		a.start(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/changes/"):
		a.state(w, r, strings.TrimPrefix(r.URL.Path, "/changes/"))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/changes/") && strings.HasSuffix(r.URL.Path, "/approval"):
		a.approve(w, r, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/changes/"), "/approval"))
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

func (a *api) start(w http.ResponseWriter, r *http.Request) {
	var request changeworkflow.ChangeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	request.RunID, _ = session.NewID()
	if request.IdempotencyKey == "" {
		request.IdempotencyKey = request.RunID
	}
	if err := changeworkflow.ValidateRequest(request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_, err := a.temporal.ExecuteWorkflow(r.Context(), client.StartWorkflowOptions{
		ID: "change-" + request.RunID, TaskQueue: changeworkflow.TaskQueue,
		WorkflowExecutionTimeout: 24 * time.Hour,
		WorkflowIDReusePolicy:    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
	}, changeworkflow.ChangeWorkflow, request)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to start workflow"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"run_id": request.RunID})
}

func (a *api) state(w http.ResponseWriter, r *http.Request, id string) {
	encoded, err := a.temporal.QueryWorkflow(r.Context(), "change-"+id, "", changeworkflow.GetStateQuery)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to query workflow"})
		return
	}
	var status changeworkflow.ExecutionStatus
	if err := encoded.Get(&status); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to decode workflow state"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *api) approve(w http.ResponseWriter, r *http.Request, id string) {
	var decision changeworkflow.ApprovalDecision
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&decision); err != nil || decision.Approver == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid approval"})
		return
	}
	if err := a.temporal.SignalWorkflow(r.Context(), "change-"+id, "", changeworkflow.ApprovalSignal, decision); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "failed to signal approval"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "signal accepted"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
