package workbench

import (
	"context"
	"sync"

	"go-ai-agent/internal/store"
	changeworkflow "go-ai-agent/internal/workflow"
)

// OfflineChanges drives the existing simulator for mock-only deployments.
type OfflineChanges struct {
	mu        sync.Mutex
	simulator *changeworkflow.ChangeSimulator
	requests  map[string]changeworkflow.ChangeRequest
	states    map[string]changeworkflow.ExecutionStatus
}

func NewOfflineChanges() *OfflineChanges {
	return &OfflineChanges{
		simulator: changeworkflow.NewChangeSimulator(),
		requests:  make(map[string]changeworkflow.ChangeRequest),
		states:    make(map[string]changeworkflow.ExecutionStatus),
	}
}

func (c *OfflineChanges) Start(ctx context.Context, request changeworkflow.ChangeRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.states[request.RunID]; exists {
		return nil
	}
	if err := c.simulator.ValidateChange(ctx, request); err != nil {
		return err
	}
	c.requests[request.RunID] = request
	c.states[request.RunID] = changeworkflow.ExecutionStatus{State: changeworkflow.StateWaitingApproval}
	return nil
}

func (c *OfflineChanges) State(_ context.Context, runID string) (changeworkflow.ExecutionStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	status, ok := c.states[runID]
	if !ok {
		return changeworkflow.ExecutionStatus{}, store.ErrNotFound
	}
	return status, nil
}

func (c *OfflineChanges) Signal(ctx context.Context, runID string, decision changeworkflow.ApprovalDecision) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	status, ok := c.states[runID]
	if !ok {
		return store.ErrNotFound
	}
	if status.State != changeworkflow.StateWaitingApproval {
		return nil
	}
	if !decision.Approved {
		status.State = changeworkflow.StateRejected
		c.states[runID] = status
		return nil
	}
	request := c.requests[runID]
	if err := c.simulator.AuthorizeApproval(ctx, request, decision); err != nil {
		status.State = changeworkflow.StateFailed
		c.states[runID] = status
		return err
	}
	result, err := c.simulator.ExecuteChange(ctx, request)
	if err == nil {
		err = c.simulator.VerifyChange(ctx, result)
	}
	if err != nil {
		status.State = changeworkflow.StateFailed
		c.states[runID] = status
		return err
	}
	status.State = changeworkflow.StateSucceeded
	status.Result = result
	c.states[runID] = status
	return nil
}
