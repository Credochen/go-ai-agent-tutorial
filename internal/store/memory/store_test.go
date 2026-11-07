package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/store"
	"go-ai-agent/internal/store/memory"
)

func TestCreateRunIsIdempotentAndTenantScoped(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	created, err := repository.CreateRun(ctx, &run, nil)
	if err != nil || !created || run.Version != 1 {
		t.Fatalf("CreateRun created=%v version=%d err=%v", created, run.Version, err)
	}
	duplicate := testRun("tenant-a", "different-id", "request-1")
	created, err = repository.CreateRun(ctx, &duplicate, nil)
	if err != nil || created || duplicate.ID != "run-1" {
		t.Fatalf("duplicate created=%v run=%+v err=%v", created, duplicate, err)
	}
	conflicting := testRun("tenant-a", "another-id", "request-1")
	conflicting.Input = json.RawMessage(`{"query":"changed"}`)
	if _, err := repository.CreateRun(ctx, &conflicting, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("idempotency conflict = %v", err)
	}
	if _, err := repository.GetRun(ctx, "tenant-b", "run-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant GetRun = %v", err)
	}
	events, err := repository.ListEvents(ctx, "tenant-a", "run-1", 0, 10)
	if err != nil || len(events) != 1 || events[0].Sequence != 1 || events[0].Type != "run.created" {
		t.Fatalf("initial events = %+v, %v", events, err)
	}
}

func TestCreateRunRejectsInvalidApprovalAtomically(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	approval := &store.Approval{ID: "approval-1", RunID: run.ID, TenantID: "tenant-b", Status: store.ApprovalPending}
	if _, err := repository.CreateRun(ctx, &run, approval); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("invalid approval = %v", err)
	}
	if _, err := repository.GetRun(ctx, "tenant-a", run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("invalid approval left a partial run: %v", err)
	}
}

func TestIdempotentChangeReturnsOriginalApproval(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	run.Kind = store.KindSimulatedChange
	approval := &store.Approval{ID: "approval-1", RunID: run.ID, TenantID: run.TenantID, Status: store.ApprovalPending}
	if _, err := repository.CreateRun(ctx, &run, approval); err != nil {
		t.Fatal(err)
	}
	duplicate := testRun("tenant-a", "run-2", "request-1")
	duplicate.Kind = store.KindSimulatedChange
	duplicateApproval := &store.Approval{ID: "approval-2", RunID: duplicate.ID, TenantID: duplicate.TenantID, Status: store.ApprovalPending}
	created, err := repository.CreateRun(ctx, &duplicate, duplicateApproval)
	if err != nil || created || duplicate.ID != run.ID || duplicateApproval.ID != approval.ID || duplicateApproval.RunID != run.ID {
		t.Fatalf("idempotent change run=%+v approval=%+v created=%v err=%v", duplicate, duplicateApproval, created, err)
	}
}

func TestCreateRunRejectsApprovalIDCollision(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	first := testRun("tenant-a", "run-1", "request-1")
	approval := &store.Approval{ID: "shared-approval", RunID: first.ID, TenantID: first.TenantID, Status: store.ApprovalPending}
	if _, err := repository.CreateRun(ctx, &first, approval); err != nil {
		t.Fatal(err)
	}
	second := testRun("tenant-a", "run-2", "request-2")
	collision := &store.Approval{ID: "shared-approval", RunID: second.ID, TenantID: second.TenantID, Status: store.ApprovalPending}
	if _, err := repository.CreateRun(ctx, &second, collision); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("approval ID collision = %v", err)
	}
	if _, err := repository.GetRun(ctx, second.TenantID, second.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("collision left a partial run: %v", err)
	}
}

func TestSaveRunUsesCASAndReplaysEvents(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	run.Steps = []store.Step{{ID: "step-1", Kind: "retrieve", Status: "succeeded"}}
	if _, err := repository.CreateRun(ctx, &run, nil); err != nil {
		t.Fatal(err)
	}
	immutable := run
	immutable.UserID = "mallory"
	if _, err := repository.SaveRun(ctx, &immutable, 1, store.Event{}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("mutable owner SaveRun = %v", err)
	}
	run.Status = store.StatusRunning
	run.Output = json.RawMessage(`{"answer":"controlled"}`)
	event, err := repository.SaveRun(ctx, &run, 1, store.Event{Type: "run.started", Data: json.RawMessage(`{"safe":true}`)})
	if err != nil || event.Sequence != 2 || run.Version != 2 {
		t.Fatalf("SaveRun event=%+v version=%d err=%v", event, run.Version, err)
	}
	run.Status = store.StatusFailed
	if _, err := repository.SaveRun(ctx, &run, 1, store.Event{Type: "run.failed"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale SaveRun = %v", err)
	}
	run.Output[0] = 'X'
	run.Steps[0].Kind = "mutated"
	persisted, err := repository.GetRun(ctx, "tenant-a", "run-1")
	if err != nil || persisted.Status != store.StatusRunning || string(persisted.Output[0:1]) != "{" || persisted.Steps[0].Kind != "retrieve" {
		t.Fatalf("persisted run was aliased: %+v, %v", persisted, err)
	}
	events, err := repository.ListEvents(ctx, "tenant-a", "run-1", 1, 10)
	if err != nil || len(events) != 1 || events[0].Sequence != 2 || events[0].Type != "run.started" {
		t.Fatalf("replayed events = %+v, %v", events, err)
	}
}

func TestApprovalDecisionIsAtomicAndIdempotent(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	approval := &store.Approval{
		ID: "approval-1", RunID: run.ID, TenantID: run.TenantID,
		Status: store.ApprovalPending, ExpectedVersion: 1, ExpiresAt: time.Now().Add(time.Hour),
	}
	if _, err := repository.CreateRun(ctx, &run, approval); err != nil {
		t.Fatal(err)
	}
	decided, repeated, err := repository.DecideApproval(ctx, "tenant-a", approval.ID, true, "senior-oncall", time.Now())
	if err != nil || repeated || decided.Status != store.ApprovalApproved || decided.Approver != "senior-oncall" {
		t.Fatalf("DecideApproval = %+v repeated=%v err=%v", decided, repeated, err)
	}
	_, repeated, err = repository.DecideApproval(ctx, "tenant-a", approval.ID, true, "senior-oncall", time.Now())
	if err != nil || !repeated {
		t.Fatalf("repeated decision = %v, %v", repeated, err)
	}
	if _, _, err := repository.DecideApproval(ctx, "tenant-a", approval.ID, false, "senior-oncall", time.Now()); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("conflicting decision = %v", err)
	}
	if _, _, err := repository.DecideApproval(ctx, "tenant-b", approval.ID, true, "senior-oncall", time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant decision = %v", err)
	}
	events, _ := repository.ListEvents(ctx, "tenant-a", run.ID, 0, 10)
	if len(events) != 2 || events[1].Type != "approval.decided" {
		t.Fatalf("approval events = %+v", events)
	}
}

func TestExpiredApprovalCannotBeDecided(t *testing.T) {
	repository := memory.New()
	ctx := context.Background()
	run := testRun("tenant-a", "run-1", "request-1")
	now := time.Now()
	approval := &store.Approval{ID: "approval-1", RunID: run.ID, TenantID: run.TenantID, Status: store.ApprovalPending, ExpiresAt: now}
	if _, err := repository.CreateRun(ctx, &run, approval); err != nil {
		t.Fatal(err)
	}
	decided, _, err := repository.DecideApproval(ctx, "tenant-a", approval.ID, true, "senior-oncall", now)
	if !errors.Is(err, store.ErrApprovalExpired) || decided.Status != store.ApprovalExpired {
		t.Fatalf("expired decision = %+v, %v", decided, err)
	}
}

func TestConcurrentIdempotentCreateHasOneWinner(t *testing.T) {
	repository := memory.New()
	var winners atomic.Int32
	var wg sync.WaitGroup
	for index := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run := testRun("tenant-a", fmt.Sprintf("run-%d", index), "shared-key")
			created, err := repository.CreateRun(context.Background(), &run, nil)
			if err != nil {
				t.Errorf("CreateRun: %v", err)
				return
			}
			if created {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("winners = %d", winners.Load())
	}
}

func testRun(tenant, id, key string) store.Run {
	return store.Run{
		ID: id, TenantID: tenant, UserID: "alice", Kind: store.KindKnowledgeQA,
		Status: store.StatusQueued, IdempotencyKey: key, Input: json.RawMessage(`{"query":"cpu"}`),
	}
}
