package workflow

import "time"

type State string

const (
	StateCreated         State = "CREATED"
	StateRunning         State = "RUNNING"
	StateWaitingApproval State = "WAITING_APPROVAL"
	StateExecuting       State = "EXECUTING"
	StateVerifying       State = "VERIFYING"
	StateSucceeded       State = "SUCCEEDED"
	StateFailed          State = "FAILED"
	StateCancelled       State = "CANCELLED"
	StateApprovalExpired State = "APPROVAL_EXPIRED"
	StateRejected        State = "REJECTED"
	TaskQueue                  = "incident-change"
)

type ChangeRequest struct {
	RunID           string        `json:"run_id"`
	TenantID        string        `json:"tenant_id"`
	ResourceID      string        `json:"resource_id"`
	Action          string        `json:"action"`
	ExpectedVersion int           `json:"expected_version"`
	RequestedBy     string        `json:"requested_by"`
	IdempotencyKey  string        `json:"idempotency_key"`
	ApprovalTimeout time.Duration `json:"approval_timeout"`
}

type ApprovalDecision struct {
	Approved        bool   `json:"approved"`
	Approver        string `json:"approver"`
	ExpectedVersion int    `json:"expected_version"`
}

type ChangeResult struct {
	RunID      string `json:"run_id"`
	TenantID   string `json:"tenant_id"`
	ResourceID string `json:"resource_id"`
	OldVersion int    `json:"old_version"`
	NewVersion int    `json:"new_version"`
	Simulated  bool   `json:"simulated"`
	Idempotent bool   `json:"idempotent"`
}

type ExecutionStatus struct {
	State  State        `json:"state"`
	Result ChangeResult `json:"result"`
	Reason string       `json:"reason"`
}
