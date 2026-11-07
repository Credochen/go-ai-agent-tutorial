package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	driver "github.com/go-sql-driver/mysql"
	"go-ai-agent/internal/store"
)

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store {
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(time.Minute)
	return &Store{db: db}
}

func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, errors.New("mysql: open failed")
	}
	repository := New(db)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, errors.New("mysql: connection failed")
	}
	return repository, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db }

// jsonEquivalent reports whether two JSON payloads are semantically equal.
// MySQL normalizes JSON columns (key order, whitespace) on storage, so a
// replayed create must not compare stored input bytes with the raw request.
func jsonEquivalent(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var first, second any
	if json.Unmarshal(a, &first) != nil || json.Unmarshal(b, &second) != nil {
		return false
	}
	return reflect.DeepEqual(first, second)
}

func (s *Store) CreateRun(ctx context.Context, run *store.Run, approval *store.Approval) (bool, error) {
	if run == nil || run.ID == "" || run.TenantID == "" || run.UserID == "" || run.IdempotencyKey == "" {
		return false, store.ErrInvalid
	}
	if approval != nil && (approval.ID == "" || approval.RunID != run.ID || approval.TenantID != run.TenantID || approval.Status != store.ApprovalPending) {
		return false, store.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("mysql: begin create run: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	run.Version = 1
	run.CreatedAt = now
	run.UpdatedAt = now
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_runs (
		tenant_id, run_id, user_id, kind, status, idempotency_key, input_json, output_json,
		prompt_tokens, completion_tokens, total_tokens, cost, failure_kind, version,
		created_at, updated_at, started_at, finished_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.TenantID, run.ID, run.UserID, run.Kind, run.Status, run.IdempotencyKey, run.Input, nullableJSON(run.Output),
		run.Usage.PromptTokens, run.Usage.CompletionTokens, run.Usage.TotalTokens, run.Usage.Cost,
		run.FailureKind, run.Version, run.CreatedAt, run.UpdatedAt, run.StartedAt, run.FinishedAt,
	)
	if err != nil {
		if isDuplicate(err) {
			if rollbackErr := tx.Rollback(); rollbackErr != nil {
				return false, fmt.Errorf("mysql: rollback duplicate run: %w", rollbackErr)
			}
			return s.loadIdempotent(ctx, run, approval)
		}
		return false, fmt.Errorf("mysql: insert run: %w", err)
	}
	if _, err := insertEvent(ctx, tx, run.TenantID, run.ID, 1, store.Event{Type: "run.created"}, now); err != nil {
		return false, err
	}
	if approval != nil {
		approval.CreatedAt = now
		_, err = tx.ExecContext(ctx, `INSERT INTO tool_approvals (
			tenant_id, approval_id, run_id, status, expected_version, approver, created_at, expires_at, decided_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, approval.TenantID, approval.ID, approval.RunID, approval.Status,
			approval.ExpectedVersion, approval.Approver, approval.CreatedAt, approval.ExpiresAt, approval.DecidedAt)
		if err != nil {
			if isDuplicate(err) {
				return false, store.ErrConflict
			}
			return false, fmt.Errorf("mysql: insert approval: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("mysql: commit create run: %w", err)
	}
	return true, nil
}

func (s *Store) loadIdempotent(ctx context.Context, run *store.Run, approval *store.Approval) (bool, error) {
	var runID string
	err := s.db.QueryRowContext(ctx, "SELECT run_id FROM agent_runs WHERE tenant_id = ? AND idempotency_key = ?", run.TenantID, run.IdempotencyKey).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, store.ErrConflict
	}
	if err != nil {
		return false, fmt.Errorf("mysql: load idempotent run: %w", err)
	}
	existing, err := s.GetRun(ctx, run.TenantID, runID)
	if err != nil {
		return false, err
	}
	if existing.Kind != run.Kind || existing.UserID != run.UserID || !jsonEquivalent(existing.Input, run.Input) {
		return false, store.ErrConflict
	}
	*run = existing
	if approval != nil {
		var found store.Approval
		err := s.db.QueryRowContext(ctx, `SELECT approval_id, run_id, tenant_id, status, expected_version, approver, created_at, expires_at, decided_at
			FROM tool_approvals WHERE tenant_id = ? AND run_id = ?`, run.TenantID, run.ID).Scan(
			&found.ID, &found.RunID, &found.TenantID, &found.Status, &found.ExpectedVersion,
			&found.Approver, &found.CreatedAt, &found.ExpiresAt, &found.DecidedAt,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return false, store.ErrConflict
		}
		if err != nil {
			return false, fmt.Errorf("mysql: load idempotent approval: %w", err)
		}
		*approval = found
	}
	return false, nil
}

func (s *Store) GetRun(ctx context.Context, tenantID, runID string) (store.Run, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return store.Run{}, fmt.Errorf("mysql: begin get run: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT run_id, tenant_id, user_id, kind, status, idempotency_key,
		input_json, output_json, prompt_tokens, completion_tokens, total_tokens, cost, failure_kind,
		version, created_at, updated_at, started_at, finished_at
		FROM agent_runs WHERE tenant_id = ? AND run_id = ?`, tenantID, runID)
	run, err := scanRun(row)
	if err != nil {
		return store.Run{}, mapNotFound(fmt.Errorf("mysql: get run: %w", err))
	}
	rows, err := tx.QueryContext(ctx, `SELECT step_id, kind, status, input_ref, output_ref, evidence_json,
		latency_ms, prompt_tokens, completion_tokens, total_tokens, cost, error_kind
		FROM agent_steps WHERE tenant_id = ? AND run_id = ? ORDER BY step_id`, tenantID, runID)
	if err != nil {
		return store.Run{}, fmt.Errorf("mysql: list steps: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var step store.Step
		var evidence []byte
		if err := rows.Scan(&step.ID, &step.Kind, &step.Status, &step.InputRef, &step.OutputRef, &evidence,
			&step.LatencyMillis, &step.Usage.PromptTokens, &step.Usage.CompletionTokens,
			&step.Usage.TotalTokens, &step.Usage.Cost, &step.ErrorKind); err != nil {
			return store.Run{}, fmt.Errorf("mysql: scan step: %w", err)
		}
		step.Evidence = append(json.RawMessage(nil), evidence...)
		run.Steps = append(run.Steps, step)
	}
	if err := rows.Err(); err != nil {
		return store.Run{}, fmt.Errorf("mysql: iterate steps: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return store.Run{}, fmt.Errorf("mysql: commit get run: %w", err)
	}
	return run, nil
}

func (s *Store) ListActive(ctx context.Context, offset, limit int) ([]store.Run, error) {
	if offset < 0 {
		return nil, store.ErrInvalid
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tenant_id, run_id FROM agent_runs
		WHERE status IN ('queued', 'running', 'waiting_approval') ORDER BY created_at, run_id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("mysql: list active runs: %w", err)
	}
	type runRef struct{ tenantID, runID string }
	refs := make([]runRef, 0)
	for rows.Next() {
		var ref runRef
		if err := rows.Scan(&ref.tenantID, &ref.runID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("mysql: scan active run: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("mysql: iterate active runs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("mysql: close active runs: %w", err)
	}
	runs := make([]store.Run, 0, len(refs))
	for _, ref := range refs {
		run, err := s.GetRun(ctx, ref.tenantID, ref.runID)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func (s *Store) SaveRun(ctx context.Context, run *store.Run, expectedVersion uint64, event store.Event) (store.Event, error) {
	if run == nil {
		return store.Event{}, store.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Event{}, fmt.Errorf("mysql: begin save run: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var userID, idempotencyKey string
	var kind store.RunKind
	var input []byte
	var version uint64
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT user_id, kind, idempotency_key, input_json, version, created_at
		FROM agent_runs WHERE tenant_id = ? AND run_id = ? FOR UPDATE`, run.TenantID, run.ID).Scan(
		&userID, &kind, &idempotencyKey, &input, &version, &createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Event{}, store.ErrNotFound
	}
	if err != nil {
		return store.Event{}, fmt.Errorf("mysql: lock run: %w", err)
	}
	if version != expectedVersion || userID != run.UserID || kind != run.Kind || idempotencyKey != run.IdempotencyKey || !jsonEquivalent(input, run.Input) {
		return store.Event{}, store.ErrConflict
	}
	now := time.Now().UTC()
	run.Version = version + 1
	run.CreatedAt = createdAt
	run.UpdatedAt = now
	result, err := tx.ExecContext(ctx, `UPDATE agent_runs SET status = ?, output_json = ?, prompt_tokens = ?,
		completion_tokens = ?, total_tokens = ?, cost = ?, failure_kind = ?, version = ?, updated_at = ?,
		started_at = ?, finished_at = ? WHERE tenant_id = ? AND run_id = ? AND version = ?`,
		run.Status, nullableJSON(run.Output), run.Usage.PromptTokens, run.Usage.CompletionTokens,
		run.Usage.TotalTokens, run.Usage.Cost, run.FailureKind, run.Version, run.UpdatedAt,
		run.StartedAt, run.FinishedAt, run.TenantID, run.ID, expectedVersion,
	)
	if err != nil {
		return store.Event{}, fmt.Errorf("mysql: update run: %w", err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return store.Event{}, store.ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM agent_steps WHERE tenant_id = ? AND run_id = ?", run.TenantID, run.ID); err != nil {
		return store.Event{}, fmt.Errorf("mysql: replace steps: %w", err)
	}
	for _, step := range run.Steps {
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_steps (
			tenant_id, run_id, step_id, kind, status, input_ref, output_ref, evidence_json,
			latency_ms, prompt_tokens, completion_tokens, total_tokens, cost, error_kind
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, run.TenantID, run.ID, step.ID, step.Kind,
			step.Status, step.InputRef, step.OutputRef, nullableJSON(step.Evidence), step.LatencyMillis,
			step.Usage.PromptTokens, step.Usage.CompletionTokens, step.Usage.TotalTokens, step.Usage.Cost, step.ErrorKind)
		if err != nil {
			return store.Event{}, fmt.Errorf("mysql: insert step: %w", err)
		}
	}
	var savedEvent store.Event
	if event.Type != "" {
		sequence, err := nextSequence(ctx, tx, run.TenantID, run.ID)
		if err != nil {
			return store.Event{}, err
		}
		savedEvent, err = insertEvent(ctx, tx, run.TenantID, run.ID, sequence, event, now)
		if err != nil {
			return store.Event{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Event{}, fmt.Errorf("mysql: commit save run: %w", err)
	}
	return savedEvent, nil
}

func (s *Store) ListEvents(ctx context.Context, tenantID, runID string, after int64, limit int) ([]store.Event, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, "SELECT 1 FROM agent_runs WHERE tenant_id = ? AND run_id = ?", tenantID, runID).Scan(&exists)
	if err != nil {
		return nil, mapNotFound(fmt.Errorf("mysql: check event owner: %w", err))
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT event_id, tenant_id, run_id, sequence, type, data_json, created_at
		FROM agent_events WHERE tenant_id = ? AND run_id = ? AND sequence > ? ORDER BY sequence LIMIT ?`, tenantID, runID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("mysql: list events: %w", err)
	}
	defer rows.Close()
	events := make([]store.Event, 0)
	for rows.Next() {
		var event store.Event
		var data []byte
		if err := rows.Scan(&event.ID, &event.TenantID, &event.RunID, &event.Sequence, &event.Type, &data, &event.CreatedAt); err != nil {
			return nil, fmt.Errorf("mysql: scan event: %w", err)
		}
		event.Data = append(json.RawMessage(nil), data...)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("mysql: iterate events: %w", err)
	}
	return events, nil
}

func (s *Store) GetApproval(ctx context.Context, tenantID, approvalID string) (store.Approval, error) {
	row := s.db.QueryRowContext(ctx, `SELECT approval_id, run_id, tenant_id, status, expected_version, approver,
		created_at, expires_at, decided_at FROM tool_approvals WHERE tenant_id = ? AND approval_id = ?`, tenantID, approvalID)
	approval, err := scanApproval(row)
	if err != nil {
		return store.Approval{}, mapNotFound(fmt.Errorf("mysql: get approval: %w", err))
	}
	return approval, nil
}

func (s *Store) DecideApproval(ctx context.Context, tenantID, approvalID string, approved bool, approver string, now time.Time) (store.Approval, bool, error) {
	if approver == "" {
		return store.Approval{}, false, store.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Approval{}, false, fmt.Errorf("mysql: begin approval: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, `SELECT approval_id, run_id, tenant_id, status, expected_version, approver,
		created_at, expires_at, decided_at FROM tool_approvals WHERE tenant_id = ? AND approval_id = ? FOR UPDATE`, tenantID, approvalID)
	approval, err := scanApproval(row)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Approval{}, false, store.ErrNotFound
	}
	if err != nil {
		return store.Approval{}, false, fmt.Errorf("mysql: lock approval: %w", err)
	}
	desired := store.ApprovalRejected
	if approved {
		desired = store.ApprovalApproved
	}
	if approval.Status != store.ApprovalPending {
		if approval.Status == desired && approval.Approver == approver {
			return approval, true, nil
		}
		return approval, false, store.ErrConflict
	}
	var version uint64
	if err := tx.QueryRowContext(ctx, "SELECT version FROM agent_runs WHERE tenant_id = ? AND run_id = ? FOR UPDATE", tenantID, approval.RunID).Scan(&version); err != nil {
		return store.Approval{}, false, mapNotFound(fmt.Errorf("mysql: lock approval run: %w", err))
	}
	now = now.UTC()
	terminalErr := error(nil)
	if !approval.ExpiresAt.IsZero() && !now.Before(approval.ExpiresAt) {
		approval.Status = store.ApprovalExpired
		terminalErr = store.ErrApprovalExpired
	} else {
		approval.Status = desired
		approval.Approver = approver
		approval.DecidedAt = &now
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tool_approvals SET status = ?, approver = ?, decided_at = ?
		WHERE tenant_id = ? AND approval_id = ?`, approval.Status, approval.Approver, approval.DecidedAt, tenantID, approvalID); err != nil {
		return store.Approval{}, false, fmt.Errorf("mysql: update approval: %w", err)
	}
	sequence, err := nextSequence(ctx, tx, tenantID, approval.RunID)
	if err != nil {
		return store.Approval{}, false, err
	}
	eventType := "approval.decided"
	if terminalErr != nil {
		eventType = "approval.expired"
	}
	data, _ := json.Marshal(map[string]string{"approval_id": approval.ID, "status": string(approval.Status)})
	if _, err := insertEvent(ctx, tx, tenantID, approval.RunID, sequence, store.Event{Type: eventType, Data: data}, now); err != nil {
		return store.Approval{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return store.Approval{}, false, fmt.Errorf("mysql: commit approval: %w", err)
	}
	return approval, false, terminalErr
}

type rowScanner interface{ Scan(...any) error }

func scanRun(row rowScanner) (store.Run, error) {
	var run store.Run
	var input, output []byte
	err := row.Scan(&run.ID, &run.TenantID, &run.UserID, &run.Kind, &run.Status, &run.IdempotencyKey,
		&input, &output, &run.Usage.PromptTokens, &run.Usage.CompletionTokens, &run.Usage.TotalTokens,
		&run.Usage.Cost, &run.FailureKind, &run.Version, &run.CreatedAt, &run.UpdatedAt, &run.StartedAt, &run.FinishedAt)
	run.Input = append(json.RawMessage(nil), input...)
	run.Output = append(json.RawMessage(nil), output...)
	return run, err
}

func scanApproval(row rowScanner) (store.Approval, error) {
	var approval store.Approval
	err := row.Scan(&approval.ID, &approval.RunID, &approval.TenantID, &approval.Status, &approval.ExpectedVersion,
		&approval.Approver, &approval.CreatedAt, &approval.ExpiresAt, &approval.DecidedAt)
	return approval, err
}

func nextSequence(ctx context.Context, tx *sql.Tx, tenantID, runID string) (int64, error) {
	var sequence int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence), 0) + 1 FROM agent_events WHERE tenant_id = ? AND run_id = ?", tenantID, runID).Scan(&sequence); err != nil {
		return 0, fmt.Errorf("mysql: next event sequence: %w", err)
	}
	return sequence, nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, tenantID, runID string, sequence int64, event store.Event, now time.Time) (store.Event, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_events (tenant_id, run_id, sequence, type, data_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, tenantID, runID, sequence, event.Type, nullableJSON(event.Data), now)
	if err != nil {
		return store.Event{}, fmt.Errorf("mysql: insert event: %w", err)
	}
	event.ID, err = result.LastInsertId()
	if err != nil {
		return store.Event{}, fmt.Errorf("mysql: event ID: %w", err)
	}
	event.TenantID = tenantID
	event.RunID = runID
	event.Sequence = sequence
	event.CreatedAt = now
	return event, nil
}

func nullableJSON(value json.RawMessage) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

func isDuplicate(err error) bool {
	var mysqlErr *driver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func mapNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	return err
}
