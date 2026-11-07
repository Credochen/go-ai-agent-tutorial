package store

import (
	"encoding/json"
	"time"
)

type RunKind string

const (
	KindKnowledgeQA     RunKind = "knowledge_qa"
	KindOpsDiagnosis    RunKind = "ops_diagnosis"
	KindSimulatedChange RunKind = "simulated_change"
)

type RunStatus string

const (
	StatusQueued          RunStatus = "queued"
	StatusRunning         RunStatus = "running"
	StatusWaitingApproval RunStatus = "waiting_approval"
	StatusSucceeded       RunStatus = "succeeded"
	StatusFailed          RunStatus = "failed"
	StatusRejected        RunStatus = "rejected"
	StatusCancelled       RunStatus = "cancelled"
)

type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	Cost             float64 `json:"cost"`
}

type Step struct {
	ID            string          `json:"step_id"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	InputRef      string          `json:"input_ref,omitempty"`
	OutputRef     string          `json:"output_ref,omitempty"`
	Evidence      json.RawMessage `json:"evidence,omitempty"`
	LatencyMillis int64           `json:"latency_ms"`
	Usage         Usage           `json:"usage"`
	ErrorKind     string          `json:"error_kind,omitempty"`
}

type Run struct {
	ID             string          `json:"run_id"`
	TenantID       string          `json:"tenant_id"`
	UserID         string          `json:"user_id"`
	Kind           RunKind         `json:"kind"`
	Status         RunStatus       `json:"status"`
	IdempotencyKey string          `json:"-"`
	Input          json.RawMessage `json:"-"`
	Output         json.RawMessage `json:"output,omitempty"`
	Steps          []Step          `json:"steps"`
	Usage          Usage           `json:"usage"`
	FailureKind    string          `json:"failure_kind,omitempty"`
	Version        uint64          `json:"version"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
}

type Event struct {
	ID        int64           `json:"-"`
	TenantID  string          `json:"-"`
	RunID     string          `json:"run_id"`
	Sequence  int64           `json:"sequence"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
	ApprovalExpired  ApprovalStatus = "expired"
)

type Approval struct {
	ID              string         `json:"approval_id"`
	RunID           string         `json:"run_id"`
	TenantID        string         `json:"-"`
	Status          ApprovalStatus `json:"status"`
	ExpectedVersion int64          `json:"expected_version"`
	Approver        string         `json:"approver,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	ExpiresAt       time.Time      `json:"expires_at"`
	DecidedAt       *time.Time     `json:"decided_at,omitempty"`
}
