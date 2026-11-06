//go:build integration

package integration_test

import (
	"context"
	"os"
	"testing"
	"time"

	"go-ai-agent/internal/session"
	changeworkflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

func TestWorkerRestartDuringApproval(t *testing.T) {
	address := os.Getenv("TEMPORAL_ADDRESS")
	if address == "" {
		t.Skip("set TEMPORAL_ADDRESS to run Temporal integration test")
	}
	temporalClient, err := client.Dial(client.Options{HostPort: address})
	if err != nil {
		t.Fatal(err)
	}
	defer temporalClient.Close()
	simulator := changeworkflow.NewChangeSimulator()
	newWorker := func() worker.Worker {
		instance := worker.New(temporalClient, changeworkflow.TaskQueue, worker.Options{})
		instance.RegisterWorkflow(changeworkflow.ChangeWorkflow)
		instance.RegisterActivity(&changeworkflow.Activities{Simulator: simulator})
		return instance
	}
	first := newWorker()
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	runID, _ := session.NewID()
	request := changeworkflow.ChangeRequest{
		RunID: runID, TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "integration", IdempotencyKey: runID, ApprovalTimeout: time.Minute,
	}
	workflowRun, err := temporalClient.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: "change-" + runID, TaskQueue: changeworkflow.TaskQueue, WorkflowExecutionTimeout: 5 * time.Minute,
	}, changeworkflow.ChangeWorkflow, request)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	first.Stop()
	second := newWorker()
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	defer second.Stop()
	decision := changeworkflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	if err := temporalClient.SignalWorkflow(context.Background(), workflowRun.GetID(), workflowRun.GetRunID(), changeworkflow.ApprovalSignal, decision); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var status changeworkflow.ExecutionStatus
	if err := workflowRun.Get(ctx, &status); err != nil {
		t.Fatal(err)
	}
	if status.State != changeworkflow.StateSucceeded || simulator.ExecutionCount() != 1 {
		t.Fatalf("status = %+v, executions = %d", status, simulator.ExecutionCount())
	}
}
