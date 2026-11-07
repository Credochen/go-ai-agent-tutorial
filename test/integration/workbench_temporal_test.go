//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"go-ai-agent/internal/workbench"
	changeworkflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

// TestWorkbenchTemporalChanges verifies the workbench ChangeClient contract
// against a real Temporal service: idempotent Start, state queries, approval
// signals, and durable completion.
func TestWorkbenchTemporalChanges(t *testing.T) {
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
	instance := worker.New(temporalClient, changeworkflow.TaskQueue, worker.Options{})
	instance.RegisterWorkflow(changeworkflow.ChangeWorkflow)
	instance.RegisterActivity(&changeworkflow.Activities{Simulator: simulator})
	if err := instance.Start(); err != nil {
		t.Fatal(err)
	}
	defer instance.Stop()

	changes := workbench.NewTemporalChanges(temporalClient)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	request := changeworkflow.ChangeRequest{
		RunID: "workbench-" + suffix, TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod",
		ExpectedVersion: 1, RequestedBy: "integration", IdempotencyKey: "key-" + suffix, ApprovalTimeout: time.Minute,
	}
	if err := changes.Start(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := changes.Start(ctx, request); err != nil {
		t.Fatalf("idempotent Start = %v", err)
	}
	status, err := changes.State(ctx, request.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != changeworkflow.StateWaitingApproval {
		t.Fatalf("initial state = %s", status.State)
	}
	if err := changes.Signal(ctx, request.RunID, changeworkflow.ApprovalDecision{
		Approved: true, Approver: "senior-oncall", ExpectedVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		status, err = changes.State(ctx, request.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State == changeworkflow.StateSucceeded || status.State == changeworkflow.StateFailed {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if status.State != changeworkflow.StateSucceeded || status.Result.NewVersion != 2 || !status.Result.Simulated {
		t.Fatalf("final status = %+v", status)
	}
	if err := changes.Signal(ctx, request.RunID, changeworkflow.ApprovalDecision{
		Approved: true, Approver: "senior-oncall", ExpectedVersion: 1,
	}); err != nil {
		t.Logf("repeated signal returned %v (workflow already closed)", err)
	}
	if executions := simulator.ExecutionCount(); executions != 1 {
		t.Fatalf("simulated change executed %d times", executions)
	}
}
