package workflow

import (
	"context"
	"fmt"
	"sync"
)

type Resource struct {
	TenantID string
	Version  int
}

type ChangeSimulator struct {
	mu         sync.Mutex
	resources  map[string]Resource
	executions map[string]ChangeResult
	executed   int
}

func NewChangeSimulator() *ChangeSimulator {
	return &ChangeSimulator{
		resources:  map[string]Resource{"tenant-a:pod/api": {TenantID: "tenant-a", Version: 1}},
		executions: make(map[string]ChangeResult),
	}
}

func (s *ChangeSimulator) ValidateChange(_ context.Context, request ChangeRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	resource, err := s.resource(request.TenantID, request.ResourceID)
	if err != nil {
		return err
	}
	if resource.Version != request.ExpectedVersion {
		return fmt.Errorf("resource version changed: expected %d, current %d", request.ExpectedVersion, resource.Version)
	}
	if request.Action != "restart-pod" {
		return fmt.Errorf("unsupported simulated action %q", request.Action)
	}
	return nil
}

func (s *ChangeSimulator) AuthorizeApproval(_ context.Context, request ChangeRequest, decision ApprovalDecision) error {
	if decision.Approver != "senior-oncall" {
		return fmt.Errorf("approver lacks incident:approve")
	}
	if decision.ExpectedVersion != request.ExpectedVersion {
		return fmt.Errorf("approval precondition does not match request")
	}
	return s.ValidateChange(context.Background(), request)
}

func (s *ChangeSimulator) ExecuteChange(_ context.Context, request ChangeRequest) (ChangeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.executions[request.IdempotencyKey]; ok {
		previous.Idempotent = true
		return previous, nil
	}
	resource, err := s.resource(request.TenantID, request.ResourceID)
	if err != nil {
		return ChangeResult{}, err
	}
	if resource.Version != request.ExpectedVersion {
		return ChangeResult{}, fmt.Errorf("resource changed before execution")
	}
	result := ChangeResult{
		RunID: request.RunID, TenantID: request.TenantID, ResourceID: request.ResourceID,
		OldVersion: resource.Version, NewVersion: resource.Version + 1, Simulated: true,
	}
	resource.Version++
	s.resources[request.TenantID+":"+request.ResourceID] = resource
	s.executions[request.IdempotencyKey] = result
	s.executed++
	return result, nil
}

func (s *ChangeSimulator) VerifyChange(_ context.Context, result ChangeResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	resource := s.resources[result.TenantID+":"+result.ResourceID]
	if resource.Version != result.NewVersion {
		return fmt.Errorf("verification failed: current version %d", resource.Version)
	}
	return nil
}

func (s *ChangeSimulator) SetVersion(tenantID, resourceID string, version int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := tenantID + ":" + resourceID
	resource := s.resources[key]
	resource.TenantID = tenantID
	resource.Version = version
	s.resources[key] = resource
}

func (s *ChangeSimulator) ExecutionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.executed
}

func (s *ChangeSimulator) resource(tenantID, resourceID string) (Resource, error) {
	resource, ok := s.resources[tenantID+":"+resourceID]
	if !ok || resource.TenantID != tenantID {
		return Resource{}, fmt.Errorf("resource not found")
	}
	return resource, nil
}
