package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/observability"
	changeworkflow "go-ai-agent/internal/workflow"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

func TestHTTPIdentityOverridesSelfReportedFields(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		temporal := &fakeTemporalClient{}
		handler := testIdentityHandler(temporal)
		request := httptest.NewRequest(http.MethodPost, "/changes", strings.NewReader(`{
			"tenant_id":"tenant-b","resource_id":"pod/api","action":"restart-pod",
			"expected_version":1,"requested_by":"attacker","idempotency_key":"request-1"
		}`))
		request.Header.Set("X-API-Key", "requester-key")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("start status = %d, body = %s", response.Code, response.Body.String())
		}
		if temporal.started.TenantID != "tenant-a" || temporal.started.RequestedBy != "requester" {
			t.Fatalf("self-reported identity reached workflow: %+v", temporal.started)
		}
	})

	t.Run("approval", func(t *testing.T) {
		temporal := &fakeTemporalClient{}
		handler := testIdentityHandler(temporal)
		request := httptest.NewRequest(http.MethodPost, "/changes/run-1/approval", strings.NewReader(`{
			"approved":true,"approver":"attacker","expected_version":1
		}`))
		request.Header.Set("X-API-Key", "approver-key")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("approval status = %d, body = %s", response.Code, response.Body.String())
		}
		if temporal.decision.Approver != "senior-oncall" {
			t.Fatalf("self-reported approver reached workflow: %+v", temporal.decision)
		}
	})
}

func TestHTTPTraceContextReachesTemporalClient(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	temporal := &fakeTemporalClient{}
	handler := observability.HTTPMiddleware(testIdentityHandler(temporal))
	request := httptest.NewRequest(http.MethodPost, "/changes/run-1/approval", strings.NewReader(`{
		"approved":true,"approver":"attacker","expected_version":1
	}`))
	request.Header.Set("X-API-Key", "approver-key")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || temporal.traceID == "" || temporal.traceID != response.Header().Get("X-Trace-ID") {
		t.Fatalf("HTTP/Temporal trace mismatch: status=%d response=%q client=%q", response.Code, response.Header().Get("X-Trace-ID"), temporal.traceID)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "http.server /changes/{change}/approval" {
		t.Fatalf("HTTP root span missing: %+v", spans)
	}
}

func TestHTTPApprovalRequiresServerGrantedPermission(t *testing.T) {
	temporal := &fakeTemporalClient{}
	handler := testIdentityHandler(temporal)
	request := httptest.NewRequest(http.MethodPost, "/changes/run-1/approval", strings.NewReader(`{
		"approved":true,"approver":"senior-oncall","expected_version":1
	}`))
	request.Header.Set("X-API-Key", "requester-key")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || temporal.signalCalls != 0 {
		t.Fatalf("forged approval status = %d, signal calls = %d", response.Code, temporal.signalCalls)
	}
}

func testIdentityHandler(temporal *fakeTemporalClient) http.Handler {
	keys := map[string]identity.Identity{
		"requester-key": {Subject: "requester", TenantID: "tenant-a", Permissions: map[string]bool{"change:create": true}},
		"approver-key":  {Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}},
	}
	return identity.APIKeyMiddleware(keys, &api{temporal: temporal})
}

type fakeTemporalClient struct {
	started     changeworkflow.ChangeRequest
	decision    changeworkflow.ApprovalDecision
	signalCalls int
	traceID     string
}

func (f *fakeTemporalClient) ExecuteWorkflow(_ context.Context, _ client.StartWorkflowOptions, _ any, args ...any) (client.WorkflowRun, error) {
	f.started = args[0].(changeworkflow.ChangeRequest)
	return nil, nil
}

func (f *fakeTemporalClient) QueryWorkflow(context.Context, string, string, string, ...any) (converter.EncodedValue, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeTemporalClient) SignalWorkflow(ctx context.Context, _ string, _ string, _ string, decision any) error {
	f.signalCalls++
	f.traceID = observability.TraceID(ctx)
	f.decision = decision.(changeworkflow.ApprovalDecision)
	return nil
}
