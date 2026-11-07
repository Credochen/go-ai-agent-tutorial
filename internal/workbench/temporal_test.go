package workbench_test

import (
	"context"
	"testing"
	"time"

	"go-ai-agent/internal/workbench"
	changeworkflow "go-ai-agent/internal/workflow"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

var _ workbench.TemporalClient = client.Client(nil)

func TestTemporalChangesUsesStableWorkflowContract(t *testing.T) {
	client := &fakeTemporalClient{}
	changes := workbench.NewTemporalChanges(client)
	request := changeworkflow.ChangeRequest{RunID: "run-1", TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod", ExpectedVersion: 1, RequestedBy: "alice", IdempotencyKey: "key-1"}
	if err := changes.Start(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if client.workflowID != "change-run-1" || client.options.TaskQueue != changeworkflow.TaskQueue || client.options.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE || client.options.WorkflowIDConflictPolicy != enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING || client.options.WorkflowExecutionTimeout != 24*time.Hour {
		t.Fatalf("workflow start id=%q options=%+v", client.workflowID, client.options)
	}
	if _, err := changes.State(context.Background(), request.RunID); err != nil {
		t.Fatal(err)
	}
	if client.queryID != "change-run-1" || client.queryType != changeworkflow.GetStateQuery {
		t.Fatalf("query = %s %s", client.queryID, client.queryType)
	}
	decision := changeworkflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	if err := changes.Signal(context.Background(), request.RunID, decision); err != nil {
		t.Fatal(err)
	}
	if client.signalID != "change-run-1" || client.signalName != changeworkflow.ApprovalSignal {
		t.Fatalf("signal = %s %s", client.signalID, client.signalName)
	}
}

type fakeTemporalClient struct {
	workflowID string
	options    client.StartWorkflowOptions
	queryID    string
	queryType  string
	signalID   string
	signalName string
}

func (f *fakeTemporalClient) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, _ any, _ ...any) (client.WorkflowRun, error) {
	f.workflowID = options.ID
	f.options = options
	return nil, nil
}

func (f *fakeTemporalClient) QueryWorkflow(_ context.Context, workflowID, runID, queryType string, _ ...any) (converter.EncodedValue, error) {
	f.queryID, f.queryType = workflowID, queryType
	return fakeEncodedValue{}, nil
}

func (f *fakeTemporalClient) SignalWorkflow(_ context.Context, workflowID, runID, signalName string, _ any) error {
	f.signalID, f.signalName = workflowID, signalName
	return nil
}

type fakeEncodedValue struct{}

func (fakeEncodedValue) HasValue() bool { return true }

func (fakeEncodedValue) Get(value any) error {
	*(value.(*changeworkflow.ExecutionStatus)) = changeworkflow.ExecutionStatus{State: changeworkflow.StateSucceeded}
	return nil
}
