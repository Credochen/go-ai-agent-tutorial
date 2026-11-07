package mysql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	driver "github.com/go-sql-driver/mysql"
	"go-ai-agent/internal/store"
	mysqlstore "go-ai-agent/internal/store/mysql"
)

func TestGetRunIsTenantScopedAndLoadsSteps(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\?").
		WithArgs("tenant-a", "run-1").WillReturnRows(runRows(now).AddRow("run-1", "tenant-a", "alice", "knowledge_qa", "queued", "key-1", `{"query":"cpu"}`, nil, 0, 0, 0, 0, "", 1, now, now, nil, nil))
	mock.ExpectQuery("SELECT .* FROM agent_steps WHERE tenant_id = \\? AND run_id = \\? ORDER BY step_id").
		WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"step_id", "kind", "status", "input_ref", "output_ref", "evidence_json", "latency_ms", "prompt_tokens", "completion_tokens", "total_tokens", "cost", "error_kind"}).AddRow("step-1", "retrieve", "succeeded", "", "", `{"source":"mock"}`, 12, 1, 2, 3, 0.1, ""))
	mock.ExpectCommit()
	run, err := repository.GetRun(context.Background(), "tenant-a", "run-1")
	if err != nil || run.ID != "run-1" || len(run.Steps) != 1 || run.Steps[0].Usage.TotalTokens != 3 {
		t.Fatalf("GetRun = %+v, %v", run, err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\?").
		WithArgs("tenant-b", "run-1").WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	if _, err := repository.GetRun(context.Background(), "tenant-b", "run-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant GetRun = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateRunPersistsCreatedEventInTransaction(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	run := store.Run{ID: "run-1", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusQueued, IdempotencyKey: "key-1", Input: json.RawMessage(`{"query":"cpu"}`)}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO agent_runs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO agent_events").WithArgs("tenant-a", "run-1", 1, "run.created", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(7, 1))
	mock.ExpectCommit()
	created, err := repository.CreateRun(context.Background(), &run, nil)
	if err != nil || !created || run.Version != 1 {
		t.Fatalf("CreateRun created=%v version=%d err=%v", created, run.Version, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateRunRollsBackBeforeIdempotentRead(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	run := store.Run{ID: "run-2", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusQueued, IdempotencyKey: "key-1", Input: json.RawMessage(`{"query":"cpu"}`)}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO agent_runs").WillReturnError(&driver.MySQLError{Number: 1062})
	mock.ExpectRollback()
	mock.ExpectQuery("SELECT run_id FROM agent_runs WHERE tenant_id = \\? AND idempotency_key = \\?").
		WithArgs("tenant-a", "key-1").WillReturnRows(sqlmock.NewRows([]string{"run_id"}).AddRow("run-1"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\?").
		WithArgs("tenant-a", "run-1").WillReturnRows(runRows(now).AddRow("run-1", "tenant-a", "alice", "knowledge_qa", "queued", "key-1", `{"query":"cpu"}`, nil, 0, 0, 0, 0, "", 1, now, now, nil, nil))
	mock.ExpectQuery("SELECT .* FROM agent_steps WHERE tenant_id = \\? AND run_id = \\? ORDER BY step_id").
		WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"step_id", "kind", "status", "input_ref", "output_ref", "evidence_json", "latency_ms", "prompt_tokens", "completion_tokens", "total_tokens", "cost", "error_kind"}))
	mock.ExpectCommit()
	created, err := repository.CreateRun(context.Background(), &run, nil)
	if err != nil || created || run.ID != "run-1" {
		t.Fatalf("idempotent create run=%+v created=%v err=%v", run, created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateRunPrimaryKeyConflictIsNotNotFound(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	run := store.Run{ID: "run-1", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusQueued, IdempotencyKey: "different-key", Input: json.RawMessage(`{"query":"cpu"}`)}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO agent_runs").WillReturnError(&driver.MySQLError{Number: 1062})
	mock.ExpectRollback()
	mock.ExpectQuery("SELECT run_id FROM agent_runs WHERE tenant_id = \\? AND idempotency_key = \\?").
		WithArgs("tenant-a", "different-key").WillReturnError(sql.ErrNoRows)
	if _, err := repository.CreateRun(context.Background(), &run, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("primary key conflict = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveRunCASConflictRollsBack(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	run := store.Run{ID: "run-1", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusRunning, IdempotencyKey: "key-1", Input: json.RawMessage(`{"query":"cpu"}`)}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"user_id", "kind", "idempotency_key", "input_json", "version", "created_at"}).AddRow("alice", "knowledge_qa", "key-1", `{"query":"cpu"}`, 2, time.Now()))
	mock.ExpectRollback()
	if _, err := repository.SaveRun(context.Background(), &run, 1, store.Event{Type: "run.started"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("CAS conflict = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveRunUpdatesStepsAndEventAtomically(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	run := store.Run{ID: "run-1", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusRunning, IdempotencyKey: "key-1", Input: json.RawMessage(`{"query":"cpu"}`), Steps: []store.Step{{ID: "step-1", Kind: "retrieve", Status: "succeeded"}}}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"user_id", "kind", "idempotency_key", "input_json", "version", "created_at"}).AddRow("alice", "knowledge_qa", "key-1", `{"query":"cpu"}`, 1, time.Now()))
	mock.ExpectExec("UPDATE agent_runs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM agent_steps").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO agent_steps").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(sequence\\), 0\\) \\+ 1 FROM agent_events").WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO agent_events").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()
	event, err := repository.SaveRun(context.Background(), &run, 1, store.Event{Type: "run.started", Data: json.RawMessage(`{"safe":true}`)})
	if err != nil || run.Version != 2 || event.ID != 9 || event.Sequence != 2 {
		t.Fatalf("SaveRun event=%+v version=%d err=%v", event, run.Version, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListEventsAndGetApprovalAreTenantScoped(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	mock.ExpectQuery("SELECT 1 FROM agent_runs WHERE tenant_id = \\? AND run_id = \\?").WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	mock.ExpectQuery("SELECT .* FROM agent_events WHERE tenant_id = \\? AND run_id = \\? AND sequence > \\? ORDER BY sequence LIMIT \\?").
		WithArgs("tenant-a", "run-1", 1, 10).WillReturnRows(sqlmock.NewRows([]string{"event_id", "tenant_id", "run_id", "sequence", "type", "data_json", "created_at"}).AddRow(2, "tenant-a", "run-1", 2, "run.started", `{"safe":true}`, now))
	events, err := repository.ListEvents(context.Background(), "tenant-a", "run-1", 1, 10)
	if err != nil || len(events) != 1 || string(events[0].Data) != `{"safe":true}` {
		t.Fatalf("ListEvents = %+v, %v", events, err)
	}
	mock.ExpectQuery("SELECT .* FROM tool_approvals WHERE tenant_id = \\? AND approval_id = \\?").
		WithArgs("tenant-a", "approval-1").WillReturnRows(sqlmock.NewRows([]string{"approval_id", "run_id", "tenant_id", "status", "expected_version", "approver", "created_at", "expires_at", "decided_at"}).AddRow("approval-1", "run-1", "tenant-a", "pending", 1, "", now, now.Add(time.Hour), nil))
	approval, err := repository.GetApproval(context.Background(), "tenant-a", "approval-1")
	if err != nil || approval.RunID != "run-1" {
		t.Fatalf("GetApproval = %+v, %v", approval, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRepeatedApprovalDoesNotWriteAnotherEvent(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM tool_approvals WHERE tenant_id = \\? AND approval_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "approval-1").WillReturnRows(sqlmock.NewRows([]string{"approval_id", "run_id", "tenant_id", "status", "expected_version", "approver", "created_at", "expires_at", "decided_at"}).AddRow("approval-1", "run-1", "tenant-a", "approved", 1, "senior-oncall", now, now.Add(time.Hour), now))
	mock.ExpectRollback()
	_, repeated, err := repository.DecideApproval(context.Background(), "tenant-a", "approval-1", true, "senior-oncall", now)
	if err != nil || !repeated {
		t.Fatalf("repeated approval = %v, %v", repeated, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDecideApprovalPersistsDecisionAndEvent(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM tool_approvals WHERE tenant_id = \\? AND approval_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "approval-1").WillReturnRows(sqlmock.NewRows([]string{"approval_id", "run_id", "tenant_id", "status", "expected_version", "approver", "created_at", "expires_at", "decided_at"}).AddRow("approval-1", "run-1", "tenant-a", "pending", 1, "", now, now.Add(time.Hour), nil))
	mock.ExpectQuery("SELECT version FROM agent_runs WHERE tenant_id = \\? AND run_id = \\? FOR UPDATE").WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(1))
	mock.ExpectExec("UPDATE tool_approvals").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(sequence\\), 0\\) \\+ 1 FROM agent_events").WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO agent_events").WillReturnResult(sqlmock.NewResult(10, 1))
	mock.ExpectCommit()
	approval, repeated, err := repository.DecideApproval(context.Background(), "tenant-a", "approval-1", true, "senior-oncall", now)
	if err != nil || repeated || approval.Status != store.ApprovalApproved || approval.Approver != "senior-oncall" {
		t.Fatalf("DecideApproval = %+v repeated=%v err=%v", approval, repeated, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExpiredApprovalCommitsExpiredState(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	now := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM tool_approvals WHERE tenant_id = \\? AND approval_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "approval-1").WillReturnRows(sqlmock.NewRows([]string{"approval_id", "run_id", "tenant_id", "status", "expected_version", "approver", "created_at", "expires_at", "decided_at"}).AddRow("approval-1", "run-1", "tenant-a", "pending", 1, "", now, now, nil))
	mock.ExpectQuery("SELECT version FROM agent_runs WHERE tenant_id = \\? AND run_id = \\? FOR UPDATE").WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(1))
	mock.ExpectExec("UPDATE tool_approvals").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(sequence\\), 0\\) \\+ 1 FROM agent_events").WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO agent_events").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()
	approval, _, err := repository.DecideApproval(context.Background(), "tenant-a", "approval-1", true, "senior-oncall", now)
	if !errors.Is(err, store.ErrApprovalExpired) || approval.Status != store.ApprovalExpired {
		t.Fatalf("expired approval = %+v, %v", approval, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveRunEventFailureRollsBackRunUpdate(t *testing.T) {
	db, mock := newMockDB(t)
	repository := mysqlstore.New(db)
	run := store.Run{ID: "run-1", TenantID: "tenant-a", UserID: "alice", Kind: store.KindKnowledgeQA, Status: store.StatusRunning, IdempotencyKey: "key-1", Input: json.RawMessage(`{"query":"cpu"}`)}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM agent_runs WHERE tenant_id = \\? AND run_id = \\? FOR UPDATE").
		WithArgs("tenant-a", "run-1").WillReturnRows(sqlmock.NewRows([]string{"user_id", "kind", "idempotency_key", "input_json", "version", "created_at"}).AddRow("alice", "knowledge_qa", "key-1", `{"query":"cpu"}`, 1, time.Now()))
	mock.ExpectExec("UPDATE agent_runs").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM agent_steps").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(sequence\\), 0\\) \\+ 1 FROM agent_events").WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO agent_events").WillReturnError(errors.New("event write failed"))
	mock.ExpectRollback()
	if _, err := repository.SaveRun(context.Background(), &run, 1, store.Event{Type: "run.started"}); err == nil {
		t.Fatal("expected event write failure")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func newMockDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

func runRows(now time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"run_id", "tenant_id", "user_id", "kind", "status", "idempotency_key", "input_json", "output_json", "prompt_tokens", "completion_tokens", "total_tokens", "cost", "failure_kind", "version", "created_at", "updated_at", "started_at", "finished_at"})
}
