package workflow_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	temporalobs "go-ai-agent/internal/observability/temporal"
	workflow "go-ai-agent/internal/workflow"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
)

func TestTemporalTracingCoversWorkflowActivitiesAndRedactsIDs(t *testing.T) {
	recorder := useWorkflowRecorder(t)
	tracingInterceptor, err := temporalobs.NewTracingInterceptor()
	if err != nil {
		t.Fatal(err)
	}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{tracingInterceptor}})
	simulator := workflow.NewChangeSimulator()
	env.RegisterWorkflow(workflow.ChangeWorkflow)
	env.RegisterActivity(&workflow.Activities{Simulator: simulator})
	env.RegisterDelayedCallback(func() {
		decision := approval()
		decision.Approver = "senior-oncall"
		env.SignalWorkflow(workflow.ApprovalSignal, decision)
	}, time.Second)
	req := request()
	req.RequestedBy = "workflow-secret-requester-7ac"
	env.ExecuteWorkflow(workflow.ChangeWorkflow, req)
	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	if _, err := env.QueryWorkflow(workflow.GetStateQuery); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	var workflowSpan, activitySpan, signalSpan, querySpan bool
	for _, span := range spans {
		workflowSpan = workflowSpan || strings.HasPrefix(span.Name(), "RunWorkflow:")
		activitySpan = activitySpan || strings.HasPrefix(span.Name(), "RunActivity:")
		signalSpan = signalSpan || strings.HasPrefix(span.Name(), "HandleSignal:")
		querySpan = querySpan || strings.HasPrefix(span.Name(), "HandleQuery:")
		assertWorkflowSpanSafe(t, span, req.RequestedBy)
		for _, item := range span.Attributes() {
			switch string(item.Key) {
			case "temporalWorkflowID", "temporalRunID", "temporalActivityID":
				t.Fatalf("high-cardinality Temporal ID entered span: %+v", item)
			}
		}
	}
	if !workflowSpan || !activitySpan || !signalSpan || !querySpan {
		t.Fatalf(
			"Temporal spans missing: workflow=%v activity=%v signal=%v query=%v spans=%d",
			workflowSpan, activitySpan, signalSpan, querySpan, len(spans),
		)
	}
}

func useWorkflowRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func assertWorkflowSpanSafe(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
	t.Helper()
	if strings.Contains(span.Status().Description, secret) || strings.Contains(span.Name(), secret) {
		t.Fatalf("secret entered Temporal span: %+v", span)
	}
	for _, item := range span.Attributes() {
		if strings.Contains(fmt.Sprint(item.Value.AsInterface()), secret) {
			t.Fatalf("secret entered Temporal attributes: %+v", span)
		}
	}
}
