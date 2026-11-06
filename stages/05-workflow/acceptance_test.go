package workflow_acceptance_test

import (
	"testing"
	"time"

	workflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/testsuite"
)

func TestApprovedSimulatedChange(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	simulator := workflow.NewChangeSimulator()
	env.RegisterWorkflow(workflow.ChangeWorkflow)
	env.RegisterActivity(&workflow.Activities{Simulator: simulator})
	request := workflow.ChangeRequest{
		RunID: "acceptance", TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "tester", IdempotencyKey: "acceptance", ApprovalTimeout: time.Minute,
	}
	decision := workflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(workflow.ApprovalSignal, decision) }, time.Second)
	env.ExecuteWorkflow(workflow.ChangeWorkflow, request)
	var status workflow.ExecutionStatus
	if err := env.GetWorkflowResult(&status); err != nil {
		t.Fatal(err)
	}
	if status.State != workflow.StateSucceeded || !status.Result.Simulated || simulator.ExecutionCount() != 1 {
		t.Fatalf("status = %+v, executions = %d", status, simulator.ExecutionCount())
	}
}
