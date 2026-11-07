package workbench_test

import (
	"context"
	"testing"

	"go-ai-agent/internal/workbench"
	changeworkflow "go-ai-agent/internal/workflow"
)

func TestOfflineChangesUsesExistingSimulatorOnce(t *testing.T) {
	changes := workbench.NewOfflineChanges()
	request := changeworkflow.ChangeRequest{RunID: "run-1", TenantID: "tenant-a", ResourceID: "pod/api", Action: "restart-pod", ExpectedVersion: 1, RequestedBy: "alice", IdempotencyKey: "key-1"}
	if err := changes.Start(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	decision := changeworkflow.ApprovalDecision{Approved: true, Approver: "senior-oncall", ExpectedVersion: 1}
	if err := changes.Signal(context.Background(), request.RunID, decision); err != nil {
		t.Fatal(err)
	}
	status, err := changes.State(context.Background(), request.RunID)
	if err != nil || status.State != changeworkflow.StateSucceeded || status.Result.OldVersion != 1 || status.Result.NewVersion != 2 || !status.Result.Simulated {
		t.Fatalf("offline status = %+v, %v", status, err)
	}
	if err := changes.Signal(context.Background(), request.RunID, decision); err != nil {
		t.Fatal(err)
	}
	status, _ = changes.State(context.Background(), request.RunID)
	if status.Result.NewVersion != 2 {
		t.Fatalf("repeated signal changed version: %+v", status.Result)
	}
}
