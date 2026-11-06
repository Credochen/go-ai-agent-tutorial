package workflow_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	workflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/testsuite"
)

type updateCallbacks struct {
	result workflow.ExecutionStatus
	err    error
}

func (c *updateCallbacks) Accept()          {}
func (c *updateCallbacks) Reject(err error) { c.err = err }
func (c *updateCallbacks) Complete(success any, err error) {
	c.err = err
	if value, ok := success.(workflow.ExecutionStatus); ok {
		c.result = value
	}
}

func request() workflow.ChangeRequest {
	return workflow.ChangeRequest{
		RunID: "run-1", TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "alice", IdempotencyKey: "run-1", ApprovalTimeout: time.Minute,
	}
}

func approval() workflow.ApprovalDecision {
	return workflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
}

func newEnvironment() (*testsuite.TestWorkflowEnvironment, *workflow.ChangeSimulator) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	simulator := workflow.NewChangeSimulator()
	env.RegisterWorkflow(workflow.ChangeWorkflow)
	env.RegisterActivity(&workflow.Activities{Simulator: simulator})
	return env, simulator
}

func TestApprovedChangeAndStateUpdate(t *testing.T) {
	env, simulator := newEnvironment()
	callbacks := &updateCallbacks{}
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(workflow.GetStateUpdate, "state-1", callbacks)
	}, 500*time.Millisecond)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, approval()) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("workflow error = %v", env.GetWorkflowError())
	}
	var status workflow.ExecutionStatus
	if err := env.GetWorkflowResult(&status); err != nil {
		t.Fatal(err)
	}
	if status.State != workflow.StateSucceeded || !status.Result.Simulated || status.Result.NewVersion != 2 {
		t.Fatalf("status = %+v", status)
	}
	if callbacks.err != nil || callbacks.result.State != workflow.StateWaitingApproval {
		t.Fatalf("update = %+v, error = %v", callbacks.result, callbacks.err)
	}
	if simulator.ExecutionCount() != 1 {
		t.Fatalf("executions = %d", simulator.ExecutionCount())
	}
}

func TestRejectedChange(t *testing.T) {
	env, simulator := newEnvironment()
	decision := approval()
	decision.Approved = false
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, decision) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	var status workflow.ExecutionStatus
	if err := env.GetWorkflowResult(&status); err != nil {
		t.Fatal(err)
	}
	if status.State != workflow.StateRejected || simulator.ExecutionCount() != 0 {
		t.Fatalf("status = %+v, executions = %d", status, simulator.ExecutionCount())
	}
}

func TestApprovalExpiry(t *testing.T) {
	env, simulator := newEnvironment()
	req := request()
	req.ApprovalTimeout = time.Second
	env.ExecuteWorkflow(workflow.ChangeWorkflow, req)
	var status workflow.ExecutionStatus
	if err := env.GetWorkflowResult(&status); err != nil {
		t.Fatal(err)
	}
	if status.State != workflow.StateApprovalExpired || simulator.ExecutionCount() != 0 {
		t.Fatalf("status = %+v", status)
	}
}

func TestUnauthorizedApprover(t *testing.T) {
	env, simulator := newEnvironment()
	decision := approval()
	decision.Approver = "untrusted-user"
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, decision) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	if env.GetWorkflowError() == nil || simulator.ExecutionCount() != 0 {
		t.Fatalf("error = %v, executions = %d", env.GetWorkflowError(), simulator.ExecutionCount())
	}
}

func TestResourceChangedBeforeApproval(t *testing.T) {
	env, simulator := newEnvironment()
	env.RegisterDelayedCallback(func() { simulator.SetVersion("tenant-a", "pod/api", 2) }, 500*time.Millisecond)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, approval()) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	if env.GetWorkflowError() == nil || simulator.ExecutionCount() != 0 {
		t.Fatalf("error = %v, executions = %d", env.GetWorkflowError(), simulator.ExecutionCount())
	}
}

func TestIdempotentExecution(t *testing.T) {
	simulator := workflow.NewChangeSimulator()
	first, err := simulator.ExecuteChange(t.Context(), request())
	if err != nil {
		t.Fatal(err)
	}
	second, err := simulator.ExecuteChange(t.Context(), request())
	if err != nil {
		t.Fatal(err)
	}
	if first.NewVersion != second.NewVersion || !second.Idempotent || simulator.ExecutionCount() != 1 {
		t.Fatalf("first = %+v, second = %+v, count = %d", first, second, simulator.ExecutionCount())
	}
}

func TestActivityRetry(t *testing.T) {
	env, simulator := newEnvironment()
	expected := workflow.ChangeResult{RunID: "run-1", TenantID: "tenant-a", ResourceID: "pod/api", OldVersion: 1, NewVersion: 2, Simulated: true}
	env.OnActivity((*workflow.Activities).ExecuteChange, mock.Anything, mock.Anything, mock.Anything).Return(workflow.ChangeResult{}, errors.New("temporary failure")).Once()
	env.OnActivity((*workflow.Activities).ExecuteChange, mock.Anything, mock.Anything, mock.Anything).Return(expected, nil).Once()
	env.OnActivity((*workflow.Activities).VerifyChange, mock.Anything, mock.Anything, mock.Anything).Return(nil)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, approval()) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	if env.GetWorkflowError() != nil {
		t.Fatalf("workflow error = %v", env.GetWorkflowError())
	}
	env.AssertExpectations(t)
	if simulator.ExecutionCount() != 0 {
		t.Fatal("mocked activity should not call simulator")
	}
}

func TestWorkflowCancellation(t *testing.T) {
	env, simulator := newEnvironment()
	env.RegisterDelayedCallback(env.CancelWorkflow, 500*time.Millisecond)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request())
	if !env.IsWorkflowCompleted() || simulator.ExecutionCount() != 0 {
		t.Fatalf("completed = %v, executions = %d", env.IsWorkflowCompleted(), simulator.ExecutionCount())
	}
	var status workflow.ExecutionStatus
	if err := env.GetWorkflowResult(&status); err == nil && status.State != workflow.StateCancelled {
		t.Fatalf("status = %+v, workflow error = %v", status, env.GetWorkflowError())
	}
}
