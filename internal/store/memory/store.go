package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/store"
)

type Store struct {
	mu        sync.RWMutex
	runs      map[string]store.Run
	idem      map[string]string
	events    map[string][]store.Event
	approvals map[string]store.Approval
	chunks    map[string]rag.Chunk
	nextEvent int64
}

func New() *Store {
	return &Store{
		runs: make(map[string]store.Run), idem: make(map[string]string),
		events: make(map[string][]store.Event), approvals: make(map[string]store.Approval),
		chunks: make(map[string]rag.Chunk),
	}
}

func (s *Store) CreateRun(_ context.Context, run *store.Run, approval *store.Approval) (bool, error) {
	if run == nil || run.ID == "" || run.TenantID == "" || run.UserID == "" || run.IdempotencyKey == "" {
		return false, store.ErrInvalid
	}
	if approval != nil && (approval.ID == "" || approval.RunID != run.ID || approval.TenantID != run.TenantID || approval.Status != store.ApprovalPending) {
		return false, store.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idemKey := s.idemKey(run.TenantID, run.IdempotencyKey)
	if existingID, ok := s.idem[idemKey]; ok {
		existing := s.runs[s.key(run.TenantID, existingID)]
		if existing.Kind != run.Kind || existing.UserID != run.UserID || !bytes.Equal(existing.Input, run.Input) {
			return false, store.ErrConflict
		}
		*run = cloneRun(existing)
		if approval != nil {
			found := false
			for _, stored := range s.approvals {
				if stored.TenantID == run.TenantID && stored.RunID == run.ID {
					*approval = cloneApproval(stored)
					found = true
					break
				}
			}
			if !found {
				return false, store.ErrConflict
			}
		}
		return false, nil
	}
	if _, exists := s.runs[s.key(run.TenantID, run.ID)]; exists {
		return false, store.ErrConflict
	}
	if approval != nil {
		if _, exists := s.approvals[s.key(approval.TenantID, approval.ID)]; exists {
			return false, store.ErrConflict
		}
	}
	now := time.Now().UTC()
	run.Version = 1
	run.CreatedAt = now
	run.UpdatedAt = now
	s.runs[s.key(run.TenantID, run.ID)] = cloneRun(*run)
	s.idem[idemKey] = run.ID
	s.appendEventLocked(run.TenantID, run.ID, store.Event{Type: "run.created"}, now)
	if approval != nil {
		approval.CreatedAt = now
		s.approvals[s.key(approval.TenantID, approval.ID)] = cloneApproval(*approval)
	}
	return true, nil
}

func (s *Store) GetRun(_ context.Context, tenantID, runID string) (store.Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	run, ok := s.runs[s.key(tenantID, runID)]
	if !ok {
		return store.Run{}, store.ErrNotFound
	}
	return cloneRun(run), nil
}

func (s *Store) ListActive(_ context.Context, offset, limit int) ([]store.Run, error) {
	if offset < 0 {
		return nil, store.ErrInvalid
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	runs := make([]store.Run, 0)
	for _, run := range s.runs {
		if run.Status != store.StatusSucceeded && run.Status != store.StatusFailed && run.Status != store.StatusRejected && run.Status != store.StatusCancelled {
			runs = append(runs, cloneRun(run))
		}
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].ID < runs[j].ID
		}
		return runs[i].CreatedAt.Before(runs[j].CreatedAt)
	})
	if offset >= len(runs) {
		return []store.Run{}, nil
	}
	runs = runs[offset:]
	if len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, nil
}

func (s *Store) SaveRun(_ context.Context, run *store.Run, expectedVersion uint64, event store.Event) (store.Event, error) {
	if run == nil {
		return store.Event{}, store.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.key(run.TenantID, run.ID)
	current, ok := s.runs[key]
	if !ok {
		return store.Event{}, store.ErrNotFound
	}
	if current.Version != expectedVersion || current.UserID != run.UserID || current.Kind != run.Kind ||
		current.IdempotencyKey != run.IdempotencyKey || !bytes.Equal(current.Input, run.Input) {
		return store.Event{}, store.ErrConflict
	}
	now := time.Now().UTC()
	run.Version = current.Version + 1
	run.CreatedAt = current.CreatedAt
	run.UpdatedAt = now
	s.runs[key] = cloneRun(*run)
	if event.Type == "" {
		return store.Event{}, nil
	}
	return s.appendEventLocked(run.TenantID, run.ID, event, now), nil
}

func (s *Store) ListEvents(_ context.Context, tenantID, runID string, after int64, limit int) ([]store.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := s.key(tenantID, runID)
	if _, ok := s.runs[key]; !ok {
		return nil, store.ErrNotFound
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	result := make([]store.Event, 0, limit)
	for _, event := range s.events[key] {
		if event.Sequence <= after {
			continue
		}
		result = append(result, cloneEvent(event))
		if len(result) == limit {
			break
		}
	}
	return result, nil
}

func (s *Store) GetApproval(_ context.Context, tenantID, approvalID string) (store.Approval, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	approval, ok := s.approvals[s.key(tenantID, approvalID)]
	if !ok {
		return store.Approval{}, store.ErrNotFound
	}
	return cloneApproval(approval), nil
}

func (s *Store) DecideApproval(_ context.Context, tenantID, approvalID string, approved bool, approver string, now time.Time) (store.Approval, bool, error) {
	if approver == "" {
		return store.Approval{}, false, store.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.key(tenantID, approvalID)
	approval, ok := s.approvals[key]
	if !ok {
		return store.Approval{}, false, store.ErrNotFound
	}
	desired := store.ApprovalRejected
	if approved {
		desired = store.ApprovalApproved
	}
	if approval.Status != store.ApprovalPending {
		if approval.Status == desired && approval.Approver == approver {
			return cloneApproval(approval), true, nil
		}
		return cloneApproval(approval), false, store.ErrConflict
	}
	now = now.UTC()
	if !approval.ExpiresAt.IsZero() && !now.Before(approval.ExpiresAt) {
		approval.Status = store.ApprovalExpired
		s.approvals[key] = approval
		s.appendEventLocked(tenantID, approval.RunID, store.Event{Type: "approval.expired", Data: approvalEventData(approval)}, now)
		return cloneApproval(approval), false, store.ErrApprovalExpired
	}
	approval.Status = desired
	approval.Approver = approver
	approval.DecidedAt = &now
	s.approvals[key] = cloneApproval(approval)
	s.appendEventLocked(tenantID, approval.RunID, store.Event{Type: "approval.decided", Data: approvalEventData(approval)}, now)
	return cloneApproval(approval), false, nil
}

func (s *Store) appendEventLocked(tenantID, runID string, event store.Event, now time.Time) store.Event {
	s.nextEvent++
	key := s.key(tenantID, runID)
	event.ID = s.nextEvent
	event.TenantID = tenantID
	event.RunID = runID
	event.Sequence = int64(len(s.events[key]) + 1)
	event.Data = append(json.RawMessage(nil), event.Data...)
	event.CreatedAt = now
	s.events[key] = append(s.events[key], event)
	return cloneEvent(event)
}

func approvalEventData(approval store.Approval) json.RawMessage {
	data, _ := json.Marshal(map[string]string{"approval_id": approval.ID, "status": string(approval.Status)})
	return data
}

func (s *Store) key(tenantID, id string) string      { return tenantID + "\x00" + id }
func (s *Store) idemKey(tenantID, key string) string { return tenantID + "\x00" + key }

func cloneRun(run store.Run) store.Run {
	run.Input = append(json.RawMessage(nil), run.Input...)
	run.Output = append(json.RawMessage(nil), run.Output...)
	run.Steps = append([]store.Step(nil), run.Steps...)
	for index := range run.Steps {
		run.Steps[index].Evidence = append(json.RawMessage(nil), run.Steps[index].Evidence...)
	}
	run.StartedAt = cloneTime(run.StartedAt)
	run.FinishedAt = cloneTime(run.FinishedAt)
	return run
}

func cloneEvent(event store.Event) store.Event {
	event.Data = append(json.RawMessage(nil), event.Data...)
	return event
}

func cloneApproval(approval store.Approval) store.Approval {
	approval.DecidedAt = cloneTime(approval.DecidedAt)
	return approval
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
