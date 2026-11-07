package workbench

import (
	"context"
	"errors"
	"time"

	changeworkflow "go-ai-agent/internal/workflow"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
)

type TemporalClient interface {
	ExecuteWorkflow(context.Context, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
	QueryWorkflow(context.Context, string, string, string, ...any) (converter.EncodedValue, error)
	SignalWorkflow(context.Context, string, string, string, any) error
}

type TemporalChanges struct{ client TemporalClient }

func NewTemporalChanges(client TemporalClient) *TemporalChanges {
	return &TemporalChanges{client: client}
}

func (c *TemporalChanges) Start(ctx context.Context, request changeworkflow.ChangeRequest) error {
	options := client.StartWorkflowOptions{
		ID:                       "change-" + request.RunID,
		TaskQueue:                changeworkflow.TaskQueue,
		WorkflowExecutionTimeout: 24 * time.Hour,
		WorkflowRunTimeout:       24 * time.Hour,
		WorkflowTaskTimeout:      10 * time.Second,
		WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
		WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
		RetryPolicy:              &temporal.RetryPolicy{MaximumAttempts: 1},
	}
	_, err := c.client.ExecuteWorkflow(ctx, options, changeworkflow.ChangeWorkflow, request)
	var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &alreadyStarted) {
		return nil
	}
	return err
}

func (c *TemporalChanges) State(ctx context.Context, runID string) (changeworkflow.ExecutionStatus, error) {
	encoded, err := c.client.QueryWorkflow(ctx, "change-"+runID, "", changeworkflow.GetStateQuery)
	if err != nil {
		return changeworkflow.ExecutionStatus{}, err
	}
	var status changeworkflow.ExecutionStatus
	if err := encoded.Get(&status); err != nil {
		return changeworkflow.ExecutionStatus{}, err
	}
	return status, nil
}

func (c *TemporalChanges) Signal(ctx context.Context, runID string, decision changeworkflow.ApprovalDecision) error {
	return c.client.SignalWorkflow(ctx, "change-"+runID, "", changeworkflow.ApprovalSignal, decision)
}
