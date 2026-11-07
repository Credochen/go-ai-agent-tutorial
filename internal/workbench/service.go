package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/store"
	changeworkflow "go-ai-agent/internal/workflow"
)

type ChangeClient interface {
	Start(context.Context, changeworkflow.ChangeRequest) error
	State(context.Context, string) (changeworkflow.ExecutionStatus, error)
	Signal(context.Context, string, changeworkflow.ApprovalDecision) error
}

type ServiceConfig struct {
	Repository    store.Repository
	Knowledge     KnowledgeEngine
	Diagnostics   DiagnosticsEngine
	Changes       ChangeClient
	ResolveActor  func(context.Context, string, string) (identity.Identity, error)
	PollInterval  time.Duration
	ChangeTimeout time.Duration
}

type Service struct {
	Repository    store.Repository
	Knowledge     KnowledgeEngine
	Diagnostics   DiagnosticsEngine
	Changes       ChangeClient
	ResolveActor  func(context.Context, string, string) (identity.Identity, error)
	PollInterval  time.Duration
	ChangeTimeout time.Duration
}

func NewService(config ServiceConfig) (*Service, error) {
	if config.Repository == nil || config.Changes == nil {
		return nil, store.ErrInvalid
	}
	if config.PollInterval <= 0 {
		config.PollInterval = 50 * time.Millisecond
	}
	if config.ChangeTimeout <= 0 {
		config.ChangeTimeout = 30 * time.Second
	}
	return &Service{
		Repository: config.Repository, Knowledge: config.Knowledge, Diagnostics: config.Diagnostics,
		Changes: config.Changes, ResolveActor: config.ResolveActor,
		PollInterval: config.PollInterval, ChangeTimeout: config.ChangeTimeout,
	}, nil
}

func (s *Service) CreateRun(ctx context.Context, actor identity.Identity, kind store.RunKind, input json.RawMessage, idempotencyKey string) (store.Run, *store.Approval, error) {
	if actor.Subject == "" || actor.TenantID == "" {
		return store.Run{}, nil, identity.ErrUnauthenticated
	}
	permission, err := runPermission(kind)
	if err != nil || !actor.Has(permission) {
		return store.Run{}, nil, identity.ErrPermissionDenied
	}
	if len(input) == 0 || len(input) > 64<<10 {
		return store.Run{}, nil, store.ErrInvalid
	}
	if err := validateRunInput(kind, input); err != nil {
		return store.Run{}, nil, err
	}
	runID := "run-" + randomID()
	if idempotencyKey == "" {
		idempotencyKey = runID
	}
	if len(idempotencyKey) > 128 {
		return store.Run{}, nil, store.ErrInvalid
	}
	run := store.Run{
		ID: runID, TenantID: actor.TenantID, UserID: actor.Subject, Kind: kind,
		Status: store.StatusQueued, IdempotencyKey: idempotencyKey, Input: append(json.RawMessage(nil), input...),
	}
	var approval *store.Approval
	if kind == store.KindSimulatedChange {
		approval = &store.Approval{
			ID: "approval-" + randomID(), RunID: runID, TenantID: actor.TenantID,
			Status: store.ApprovalPending, ExpectedVersion: changeInput(input).ExpectedVersion,
			ExpiresAt: time.Now().Add(5 * time.Minute).UTC(),
		}
	}
	created, err := s.Repository.CreateRun(ctx, &run, approval)
	if err != nil || !created {
		return run, approval, err
	}
	if kind == store.KindSimulatedChange {
		if err := s.startChange(ctx, actor, &run); err != nil {
			_ = s.failRun(ctx, &run, err)
			return run, approval, err
		}
	}
	return run, approval, nil
}

func (s *Service) ExecuteRun(ctx context.Context, actor identity.Identity, runID string) error {
	run, err := s.Repository.GetRun(ctx, actor.TenantID, runID)
	if err != nil {
		return err
	}
	if run.UserID != actor.Subject {
		return store.ErrNotFound
	}
	permission, _ := runPermission(run.Kind)
	if !actor.Has(permission) {
		return identity.ErrPermissionDenied
	}
	if terminal(run.Status) {
		return nil
	}
	if run.Kind == store.KindSimulatedChange {
		return s.syncChange(ctx, run)
	}
	now := time.Now().UTC()
	run.Status = store.StatusRunning
	run.StartedAt = &now
	if _, err := s.Repository.SaveRun(ctx, &run, run.Version, store.Event{Type: "run.started"}); err != nil {
		return err
	}
	ctx = identity.NewContext(ctx, actor)
	var output []byte
	var steps []store.Step
	var usage store.Usage
	switch run.Kind {
	case store.KindKnowledgeQA:
		if s.Knowledge == nil {
			err = errKnowledgeUnavailable
			break
		}
		input := knowledgeInput(run.Input)
		var answer rag.Answer
		answer, err = s.Knowledge.Ask(ctx, input.Query, input.TopK)
		if err == nil {
			output, _ = json.Marshal(map[string]any{"answer": answer.Text, "citations": answer.Citations})
			evidence, _ := json.Marshal(answer.Citations)
			steps = []store.Step{{ID: "retrieve-answer", Kind: "knowledge", Status: "succeeded", Evidence: evidence}}
		}
	case store.KindOpsDiagnosis:
		if s.Diagnostics == nil {
			err = errors.New("workbench: diagnostics engine unavailable")
			break
		}
		var result agent.Result
		result, err = s.Diagnostics.Diagnose(ctx, diagnosisInput(run.Input).Scenario)
		output, steps, usage = diagnosisOutput(result)
		if err == nil && result.Status != agent.StatusCompleted {
			err = fmt.Errorf("agent status %s", result.Status)
		}
	default:
		err = store.ErrInvalid
	}
	run.Output = output
	run.Steps = steps
	run.Usage = usage
	if err != nil {
		return s.failRun(ctx, &run, err)
	}
	run.Status = store.StatusSucceeded
	run.FinishedAt = timePointerNow()
	_, err = s.Repository.SaveRun(ctx, &run, run.Version, store.Event{Type: "run.succeeded", Data: run.Output})
	return err
}

func (s *Service) GetRun(ctx context.Context, actor identity.Identity, runID string) (store.Run, error) {
	run, err := s.Repository.GetRun(ctx, actor.TenantID, runID)
	if err != nil {
		return store.Run{}, err
	}
	permission, _ := runPermission(run.Kind)
	if !actor.Has(permission) && !(run.Kind == store.KindSimulatedChange && actor.Has("change:approve")) {
		return store.Run{}, identity.ErrPermissionDenied
	}
	if run.Kind == store.KindSimulatedChange && !terminal(run.Status) {
		if err := s.syncChange(ctx, run); err != nil {
			return store.Run{}, err
		}
		return s.Repository.GetRun(ctx, actor.TenantID, runID)
	}
	return run, nil
}

func (s *Service) DecideApproval(ctx context.Context, actor identity.Identity, approvalID string, approved bool) (store.Approval, error) {
	if !actor.Has("change:approve") {
		return store.Approval{}, identity.ErrPermissionDenied
	}
	approval, repeated, err := s.Repository.DecideApproval(ctx, actor.TenantID, approvalID, approved, actor.Subject, time.Now())
	if err != nil {
		return approval, err
	}
	run, err := s.Repository.GetRun(ctx, actor.TenantID, approval.RunID)
	if err != nil {
		return approval, err
	}
	if repeated && terminal(run.Status) {
		return approval, nil
	}
	decision := changeworkflow.ApprovalDecision{Approved: approved, Approver: actor.Subject, ExpectedVersion: int(approval.ExpectedVersion)}
	if err := s.Changes.Signal(ctx, approval.RunID, decision); err != nil {
		return approval, err
	}
	if err := s.waitChange(ctx, run); err != nil {
		return approval, err
	}
	return approval, nil
}

func (s *Service) Recover(ctx context.Context) error {
	if s.ResolveActor == nil {
		return errors.New("workbench: actor resolver unavailable")
	}
	pending := make([]store.Run, 0)
	for offset := 0; ; offset += 100 {
		runs, err := s.Repository.ListActive(ctx, offset, 100)
		if err != nil {
			return err
		}
		pending = append(pending, runs...)
		if len(runs) < 100 {
			break
		}
	}
	var firstErr error
	for _, run := range pending {
		actor, err := s.ResolveActor(ctx, run.TenantID, run.UserID)
		if err == nil {
			if run.Kind == store.KindSimulatedChange {
				if run.Status == store.StatusQueued {
					err = s.startChange(ctx, actor, &run)
				} else {
					err = s.syncChange(ctx, run)
				}
			} else {
				err = s.ExecuteRun(ctx, actor, run.ID)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) startChange(ctx context.Context, actor identity.Identity, run *store.Run) error {
	input := changeInput(run.Input)
	request := changeworkflow.ChangeRequest{
		RunID: run.ID, TenantID: run.TenantID, ResourceID: input.ResourceID, Action: input.Action,
		ExpectedVersion: int(input.ExpectedVersion), RequestedBy: actor.Subject, IdempotencyKey: run.IdempotencyKey,
		ApprovalTimeout: 5 * time.Minute,
	}
	if err := s.Changes.Start(ctx, request); err != nil {
		return err
	}
	run.Status = store.StatusWaitingApproval
	_, err := s.Repository.SaveRun(ctx, run, run.Version, store.Event{Type: "approval.required"})
	return err
}

func (s *Service) syncChange(ctx context.Context, run store.Run) error {
	status, err := s.Changes.State(ctx, run.ID)
	if err != nil {
		return err
	}
	mapped := store.StatusRunning
	switch status.State {
	case changeworkflow.StateCreated, changeworkflow.StateRunning, changeworkflow.StateExecuting, changeworkflow.StateVerifying:
		mapped = store.StatusRunning
	case changeworkflow.StateWaitingApproval:
		mapped = store.StatusWaitingApproval
	case changeworkflow.StateSucceeded:
		mapped = store.StatusSucceeded
	case changeworkflow.StateRejected:
		mapped = store.StatusRejected
	case changeworkflow.StateCancelled:
		mapped = store.StatusCancelled
	default:
		mapped = store.StatusFailed
	}
	output, _ := json.Marshal(status.Result)
	if mapped == run.Status && bytes.Equal(output, run.Output) {
		return nil
	}
	run.Status = mapped
	run.Output = output
	if terminal(mapped) {
		run.FinishedAt = timePointerNow()
	}
	if mapped == store.StatusFailed {
		run.FailureKind = "workflow_failed"
	}
	eventType := "change.state"
	if terminal(mapped) {
		eventType = "run." + string(mapped)
	}
	_, err = s.Repository.SaveRun(ctx, &run, run.Version, store.Event{Type: eventType, Data: output})
	return err
}

func (s *Service) waitChange(ctx context.Context, run store.Run) error {
	ctx, cancel := context.WithTimeout(ctx, s.ChangeTimeout)
	defer cancel()
	ticker := time.NewTicker(s.PollInterval)
	defer ticker.Stop()
	for {
		if err := s.syncChange(ctx, run); err != nil {
			return err
		}
		current, err := s.Repository.GetRun(ctx, run.TenantID, run.ID)
		if err != nil {
			return err
		}
		if terminal(current.Status) {
			return nil
		}
		run = current
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) failRun(ctx context.Context, run *store.Run, cause error) error {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	run.Status = store.StatusFailed
	run.FailureKind = stableFailure(cause)
	run.FinishedAt = timePointerNow()
	_, err := s.Repository.SaveRun(persistCtx, run, run.Version, store.Event{Type: "run.failed", Data: json.RawMessage(fmt.Sprintf(`{"error_kind":%q}`, run.FailureKind))})
	if err != nil {
		return err
	}
	return cause
}

func diagnosisOutput(result agent.Result) ([]byte, []store.Step, store.Usage) {
	type trace struct {
		Tool      string          `json:"tool"`
		Simulated bool            `json:"simulated"`
		Evidence  json.RawMessage `json:"evidence"`
	}
	traces := make([]trace, 0)
	steps := make([]store.Step, 0)
	for _, step := range result.Steps {
		for _, tool := range step.ToolResults {
			var payload struct {
				Simulated bool `json:"simulated"`
				Error     *struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(tool.Output, &payload)
			status, errorKind := "succeeded", ""
			if payload.Error != nil && payload.Error.Code != "" {
				status, errorKind = "failed", payload.Error.Code
			}
			traces = append(traces, trace{Tool: tool.Name, Simulated: payload.Simulated, Evidence: tool.Output})
			steps = append(steps, store.Step{ID: fmt.Sprintf("tool-%d-%s", step.Number, tool.Name), Kind: "tool", Status: status, Evidence: tool.Output, ErrorKind: errorKind})
		}
	}
	output, _ := json.Marshal(map[string]any{"answer": result.Answer, "simulated": true, "tool_traces": traces})
	return output, steps, store.Usage{PromptTokens: result.Usage.PromptTokens, CompletionTokens: result.Usage.CompletionTokens, TotalTokens: result.Usage.TotalTokens}
}

func validateRunInput(kind store.RunKind, input json.RawMessage) error {
	switch kind {
	case store.KindKnowledgeQA:
		var value struct {
			Query string `json:"query"`
			TopK  int    `json:"top_k"`
		}
		if err := strictJSON(input, &value); err != nil || strings.TrimSpace(value.Query) == "" || len(value.Query) > 4096 || value.TopK < 0 || value.TopK > 8 {
			return store.ErrInvalid
		}
	case store.KindOpsDiagnosis:
		var value struct {
			Scenario string `json:"scenario"`
		}
		if err := strictJSON(input, &value); err != nil || !validScenario(value.Scenario) {
			return store.ErrInvalid
		}
	case store.KindSimulatedChange:
		var value struct {
			ResourceID      string `json:"resource_id"`
			Action          string `json:"action"`
			ExpectedVersion int64  `json:"expected_version"`
		}
		if err := strictJSON(input, &value); err != nil || value.ResourceID == "" || value.Action != "restart-pod" || value.ExpectedVersion < 0 {
			return store.ErrInvalid
		}
	default:
		return store.ErrInvalid
	}
	return nil
}

func strictJSON(input json.RawMessage, output any) error {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return store.ErrInvalid
	}
	return nil
}

func runPermission(kind store.RunKind) (string, error) {
	switch kind {
	case store.KindKnowledgeQA:
		return "knowledge:query", nil
	case store.KindOpsDiagnosis:
		return "ops:read", nil
	case store.KindSimulatedChange:
		return "change:request", nil
	default:
		return "", store.ErrInvalid
	}
}

func validScenario(scenario string) bool {
	for _, allowed := range simulators.OpsScenarios {
		if scenario == allowed {
			return true
		}
	}
	return false
}

type knowledgeRunInput struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k"`
}

func knowledgeInput(raw json.RawMessage) knowledgeRunInput {
	var input knowledgeRunInput
	_ = json.Unmarshal(raw, &input)
	if input.TopK == 0 {
		input.TopK = 5
	}
	return input
}

func diagnosisInput(raw json.RawMessage) (input struct {
	Scenario string `json:"scenario"`
}) {
	_ = json.Unmarshal(raw, &input)
	return input
}

type changeRunInput struct {
	ResourceID      string `json:"resource_id"`
	Action          string `json:"action"`
	ExpectedVersion int64  `json:"expected_version"`
}

func changeInput(raw json.RawMessage) changeRunInput {
	var input changeRunInput
	_ = json.Unmarshal(raw, &input)
	return input
}

func stableFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var llmErr *llm.Error
	if errors.As(err, &llmErr) {
		return string(llmErr.Kind)
	}
	return "internal"
}

func terminal(status store.RunStatus) bool {
	return status == store.StatusSucceeded || status == store.StatusFailed || status == store.StatusRejected || status == store.StatusCancelled
}

func randomID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value)
}

func timePointerNow() *time.Time {
	now := time.Now().UTC()
	return &now
}
