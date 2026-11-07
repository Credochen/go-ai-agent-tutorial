//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/store"
	mysqlstore "go-ai-agent/internal/store/mysql"
	"go-ai-agent/internal/store/qdrant"
)

func TestMySQLWorkbenchMigrationAndRepository(t *testing.T) {
	dsn := os.Getenv("MYSQL_DSN")
	if dsn == "" {
		t.Skip("set MYSQL_DSN to a disposable MySQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	repository, err := mysqlstore.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if err := mysqlstore.Migrate(ctx, repository.DB()); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	run := store.Run{
		ID: "run-" + suffix, TenantID: "tenant-a", UserID: "alice", Kind: store.KindSimulatedChange,
		Status: store.StatusWaitingApproval, IdempotencyKey: "key-" + suffix,
		Input: json.RawMessage(`{"resource_id":"pod/api","action":"restart-pod"}`),
	}
	approval := &store.Approval{ID: "approval-" + suffix, RunID: run.ID, TenantID: run.TenantID, Status: store.ApprovalPending, ExpectedVersion: 1, ExpiresAt: time.Now().Add(time.Hour)}
	created, err := repository.CreateRun(ctx, &run, approval)
	if err != nil || !created {
		t.Fatalf("CreateRun = %v, %v", created, err)
	}
	duplicate := run
	duplicate.ID = "duplicate-" + suffix
	duplicateApproval := &store.Approval{ID: "duplicate-approval-" + suffix, RunID: duplicate.ID, TenantID: duplicate.TenantID, Status: store.ApprovalPending, ExpiresAt: time.Now().Add(time.Hour)}
	created, err = repository.CreateRun(ctx, &duplicate, duplicateApproval)
	if err != nil || created || duplicate.ID != run.ID || duplicateApproval.ID != approval.ID {
		t.Fatalf("idempotent CreateRun = %+v approval=%+v created=%v err=%v", duplicate, duplicateApproval, created, err)
	}
	if _, err := repository.GetRun(ctx, "tenant-b", run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant GetRun = %v", err)
	}
	decided, repeated, err := repository.DecideApproval(ctx, run.TenantID, approval.ID, true, "senior-oncall", time.Now())
	if err != nil || repeated || decided.Status != store.ApprovalApproved {
		t.Fatalf("DecideApproval = %+v, %v, %v", decided, repeated, err)
	}
	if _, repeated, err := repository.DecideApproval(ctx, run.TenantID, approval.ID, true, "senior-oncall", time.Now()); err != nil || !repeated {
		t.Fatalf("repeated DecideApproval = %v, %v", repeated, err)
	}
	if _, _, err := repository.DecideApproval(ctx, run.TenantID, approval.ID, false, "senior-oncall", time.Now()); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("conflicting DecideApproval = %v", err)
	}
	run.Status = store.StatusRunning
	if _, err := repository.SaveRun(ctx, &run, 1, store.Event{Type: "change.started"}); err != nil {
		t.Fatal(err)
	}
	run.Status = store.StatusSucceeded
	if _, err := repository.SaveRun(ctx, &run, 2, store.Event{Type: "run.succeeded"}); err != nil {
		t.Fatal(err)
	}
	stale := run
	stale.Status = store.StatusFailed
	if _, err := repository.SaveRun(ctx, &stale, 1, store.Event{Type: "run.failed"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale SaveRun = %v", err)
	}
	events, err := repository.ListEvents(ctx, run.TenantID, run.ID, 0, 100)
	if err != nil || len(events) != 4 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	for index, event := range events {
		if event.Sequence != int64(index+1) {
			t.Fatalf("event sequence = %+v", events)
		}
	}
	if err := mysqlstore.Rollback(ctx, repository.DB()); err != nil {
		t.Fatal(err)
	}
}

func TestQdrantWorkbenchChunkStore(t *testing.T) {
	baseURL := os.Getenv("QDRANT_URL")
	if baseURL == "" {
		t.Skip("set QDRANT_URL to a disposable Qdrant collection")
	}
	vectorStore, err := qdrant.New(qdrant.Config{
		BaseURL: baseURL, Collection: "workbench_integration", Internal: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	embedding := func(offset int) []float32 {
		values := make([]float32, 64)
		for index := range values {
			values[index] = float32((index+offset)%8+1) / 8
		}
		return values
	}
	chunks := []rag.Chunk{
		{DocumentID: "doc-" + suffix, Version: "v1", ChunkID: "doc-" + suffix + ":v1:0000", TenantID: "tenant-a", AllowedSubjects: nil, Text: "公开 runbook", Embedding: embedding(0)},
		{DocumentID: "doc-" + suffix, Version: "v1", ChunkID: "doc-" + suffix + ":v1:0001", TenantID: "tenant-a", AllowedSubjects: []string{"alice"}, Text: "私有 runbook", Embedding: embedding(1)},
		{DocumentID: "doc-" + suffix, Version: "v1", ChunkID: "doc-" + suffix + ":v1:0002", TenantID: "tenant-b", Text: "其他租户", Embedding: embedding(2)},
	}
	if err := vectorStore.UpsertChunks(ctx, chunks); err != nil {
		t.Fatal(err)
	}
	visible, err := vectorStore.ListChunks(ctx, "tenant-a", "alice", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 2 {
		t.Fatalf("tenant-a visible chunks = %d, want 2", len(visible))
	}
	stranger, err := vectorStore.ListChunks(ctx, "tenant-a", "bob", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(stranger) != 1 || stranger[0].ChunkID != chunks[0].ChunkID {
		t.Fatalf("subject ACL leak: %+v", stranger)
	}
	if leaked, err := vectorStore.ListChunks(ctx, "tenant-b", "alice", 10); err != nil || len(leaked) == 0 {
		t.Fatalf("tenant-b chunks missing: %+v, %v", leaked, err)
	}
	if err := vectorStore.DeleteDocument(ctx, "tenant-a", "doc-"+suffix, "v1"); err != nil {
		t.Fatal(err)
	}
	remaining, err := vectorStore.ListChunks(ctx, "tenant-a", "alice", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range remaining {
		if chunk.DocumentID == "doc-"+suffix {
			t.Fatalf("deleted document still visible: %+v", chunk)
		}
	}
}
