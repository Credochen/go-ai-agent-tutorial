package multiagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/llm"
)

type Budget struct {
	MaxTokens   int
	MaxSteps    int
	MaxDuration time.Duration
	MaxHandoffs int
}

func (b Budget) withDefaults() Budget {
	if b.MaxTokens <= 0 {
		b.MaxTokens = 12000
	}
	if b.MaxSteps <= 0 {
		b.MaxSteps = 24
	}
	if b.MaxDuration <= 0 {
		b.MaxDuration = 2 * time.Minute
	}
	if b.MaxHandoffs <= 0 {
		b.MaxHandoffs = 4
	}
	return b
}

type ConflictValue struct {
	Expert string `json:"expert"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

type Conflict struct {
	Claim  string          `json:"claim"`
	Values []ConflictValue `json:"values"`
}

type AdjudicationRequest struct {
	Task      Task       `json:"task"`
	Conflicts []Conflict `json:"conflicts"`
	Handoffs  []Handoff  `json:"handoffs"`
}

type Adjudication struct {
	Answer    string `json:"answer"`
	Corrected bool   `json:"corrected"`
	Reason    string `json:"reason,omitempty"`
}

type Adjudicator interface {
	Adjudicate(context.Context, AdjudicationRequest) (Adjudication, error)
}

type Result struct {
	Status           Status        `json:"status"`
	Answer           string        `json:"answer,omitempty"`
	Handoffs         []Handoff     `json:"handoffs"`
	Conflicts        []Conflict    `json:"conflicts"`
	Usage            llm.Usage     `json:"usage"`
	ModelSteps       int           `json:"model_steps"`
	ToolCalls        int           `json:"tool_calls"`
	ToolFailures     int           `json:"tool_failures"`
	HandoffCount     int           `json:"handoff_count"`
	HumanCorrections int           `json:"human_corrections"`
	StopReason       string        `json:"stop_reason,omitempty"`
	Duration         time.Duration `json:"duration"`
}

type SupervisorConfig struct {
	Experts     []*Expert
	Router      *Router
	Budget      Budget
	Adjudicator Adjudicator
}

type Supervisor struct {
	experts     map[string]*Expert
	router      *Router
	budget      Budget
	adjudicator Adjudicator
}

func NewSupervisor(config SupervisorConfig) (*Supervisor, error) {
	if len(config.Experts) == 0 || config.Router == nil {
		return nil, errors.New("supervisor experts and router are required")
	}
	supervisor := &Supervisor{
		experts: map[string]*Expert{}, router: config.Router,
		budget: config.Budget.withDefaults(), adjudicator: config.Adjudicator,
	}
	for _, expert := range config.Experts {
		if expert == nil || supervisor.experts[expert.Name()] != nil {
			return nil, errors.New("supervisor experts must be non-nil and unique")
		}
		supervisor.experts[expert.Name()] = expert
	}
	return supervisor, nil
}

func (s *Supervisor) Run(ctx context.Context, task Task) (result Result, err error) {
	started := time.Now()
	result.Handoffs = []Handoff{}
	result.Conflicts = []Conflict{}
	defer func() {
		result.Duration = time.Since(started)
	}()
	if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.Input) == "" {
		result.Status = StatusFailed
		return result, errors.New("task id and input are required")
	}
	parentCtx := ctx
	if parentCtx.Err() != nil {
		result.Status = StatusFailed
		result.StopReason = "caller context ended"
		return result, parentCtx.Err()
	}
	ctx, cancel := context.WithTimeout(parentCtx, s.budget.MaxDuration)
	defer cancel()

	decision, err := s.router.Route(ctx, task.Input)
	if err != nil {
		if parentCtx.Err() != nil {
			result.Status = StatusFailed
			result.StopReason = "caller context ended during routing"
			return result, parentCtx.Err()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Status = StatusBudgetExceeded
			result.StopReason = "global duration exhausted during routing"
			return result, nil
		}
		result.Status = StatusFailed
		result.StopReason = "routing failed"
		return result, err
	}
	result.Usage = addUsage(result.Usage, decision.Usage)
	if decision.Source == RouteByModel {
		result.ModelSteps++
	}
	current := decision.Expert
	if _, ok := s.experts[current]; !ok {
		result.Status = StatusFailed
		return result, fmt.Errorf("router selected unregistered expert %q", current)
	}

	for {
		if parentCtx.Err() != nil {
			result.Status = StatusFailed
			result.StopReason = "caller context ended"
			return result, parentCtx.Err()
		}
		if s.budgetExhausted(ctx, result) {
			result.Status = StatusBudgetExceeded
			result.StopReason = "global budget exhausted"
			return result, nil
		}
		expert := s.experts[current]
		localBudget, ok := s.localBudget(expert, result)
		if !ok {
			result.Status = StatusBudgetExceeded
			result.StopReason = "no global token or step budget remains"
			return result, nil
		}
		handoff, agentResult, runErr := expert.Run(ctx, task, result.Handoffs, localBudget)
		s.accumulate(&result, agentResult)
		if parentCtx.Err() != nil {
			result.Status = StatusFailed
			result.StopReason = "caller context ended during expert execution"
			return result, parentCtx.Err()
		}
		if runErr != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				result.Status = StatusBudgetExceeded
				result.StopReason = "global duration exhausted"
				return result, nil
			}
			result.Status = StatusFailed
			result.StopReason = "expert execution failed"
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			return result, runErr
		}
		if agentResult.Status != agent.StatusCompleted {
			result.Status = StatusFailed
			result.StopReason = agentResult.StopReason
			switch agentResult.Status {
			case agent.StatusMaxSteps, agent.StatusTokenBudget, agent.StatusTimeBudget:
				result.Status = StatusBudgetExceeded
			}
			return result, nil
		}
		handoff.Agent = current
		result.Handoffs = append(result.Handoffs, handoff)
		result.Conflicts = aggregateConflicts(result.Handoffs)
		if parentCtx.Err() != nil {
			result.Status = StatusFailed
			result.StopReason = "caller context ended before result aggregation"
			return result, parentCtx.Err()
		}
		if s.budgetExhausted(ctx, result) {
			result.Status = StatusBudgetExceeded
			result.StopReason = "global budget exhausted after expert response"
			return result, nil
		}

		switch handoff.Status {
		case StatusCompleted:
			return s.complete(parentCtx, ctx, task, result)
		case StatusNeedsHuman:
			result.Status = StatusNeedsHuman
			result.Answer = handoff.Answer
			result.StopReason = handoff.NextAction
			return result, nil
		case StatusFailed:
			result.Status = StatusFailed
			result.StopReason = handoff.NextAction
			return result, nil
		case StatusHandoff:
			if handoff.NextExpert == current || s.experts[handoff.NextExpert] == nil {
				result.Status = StatusFailed
				result.StopReason = "invalid handoff target"
				return result, fmt.Errorf("expert %q selected invalid target %q", current, handoff.NextExpert)
			}
			if result.HandoffCount >= s.budget.MaxHandoffs {
				result.Status = StatusHandoffLimit
				result.StopReason = "maximum handoffs reached"
				return result, nil
			}
			result.HandoffCount++
			current = handoff.NextExpert
		}
	}
}

func (s *Supervisor) complete(
	parentCtx context.Context,
	ctx context.Context,
	task Task,
	result Result,
) (Result, error) {
	if parentCtx.Err() != nil {
		result.Status = StatusFailed
		result.StopReason = "caller context ended before completion"
		return result, parentCtx.Err()
	}
	if len(result.Conflicts) == 0 {
		result.Status = StatusCompleted
		result.Answer = result.Handoffs[len(result.Handoffs)-1].Answer
		result.StopReason = "all experts completed without evidence conflicts"
		return result, nil
	}
	if s.adjudicator == nil {
		result.Status = StatusNeedsHuman
		result.StopReason = "conflicting evidence requires human adjudication"
		return result, nil
	}
	decision, err := s.adjudicator.Adjudicate(ctx, AdjudicationRequest{
		Task: task, Conflicts: result.Conflicts, Handoffs: result.Handoffs,
	})
	if parentCtx.Err() != nil {
		result.Status = StatusFailed
		result.StopReason = "caller context ended during adjudication"
		return result, parentCtx.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Status = StatusBudgetExceeded
		result.StopReason = "global duration exhausted during adjudication"
		return result, nil
	}
	if err != nil {
		result.Status = StatusFailed
		result.StopReason = "human adjudication failed"
		return result, err
	}
	if strings.TrimSpace(decision.Answer) == "" {
		result.Status = StatusFailed
		result.StopReason = "human adjudication returned an empty answer"
		return result, errors.New("adjudication answer is required")
	}
	result.Status = StatusCompleted
	result.Answer = decision.Answer
	result.StopReason = "human adjudicated conflicting evidence"
	if decision.Corrected {
		result.HumanCorrections++
	}
	return result, nil
}

func (s *Supervisor) localBudget(expert *Expert, result Result) (agent.Budget, bool) {
	remainingTokens := s.budget.MaxTokens - result.Usage.TotalTokens
	remainingSteps := s.budget.MaxSteps - result.ModelSteps
	if remainingTokens <= 0 || remainingSteps <= 0 {
		return agent.Budget{}, false
	}
	budget := expert.budget
	if budget.MaxTokens <= 0 || budget.MaxTokens > remainingTokens {
		budget.MaxTokens = remainingTokens
	}
	if budget.MaxSteps <= 0 || budget.MaxSteps > remainingSteps {
		budget.MaxSteps = remainingSteps
	}
	return budget, true
}

func (s *Supervisor) budgetExhausted(ctx context.Context, result Result) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		result.Usage.TotalTokens > s.budget.MaxTokens || result.ModelSteps > s.budget.MaxSteps
}

func (s *Supervisor) accumulate(result *Result, agentResult agent.Result) {
	result.Usage = addUsage(result.Usage, agentResult.Usage)
	result.ModelSteps += len(agentResult.Steps)
	for _, step := range agentResult.Steps {
		for _, toolResult := range step.ToolResults {
			result.ToolCalls++
			var payload struct {
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(toolResult.Output, &payload) == nil &&
				payload.Error != nil && payload.Error.Code != "" && payload.Error.Message != "" {
				result.ToolFailures++
			}
		}
	}
}

func aggregateConflicts(handoffs []Handoff) []Conflict {
	values := map[string]map[string]ConflictValue{}
	for _, handoff := range handoffs {
		for _, evidence := range handoff.Evidence {
			if values[evidence.Claim] == nil {
				values[evidence.Claim] = map[string]ConflictValue{}
			}
			if _, exists := values[evidence.Claim][evidence.Value]; !exists {
				values[evidence.Claim][evidence.Value] = ConflictValue{
					Expert: handoff.Agent, Value: evidence.Value, Source: evidence.Source,
				}
			}
		}
	}
	claims := make([]string, 0, len(values))
	for claim, byValue := range values {
		if len(byValue) > 1 {
			claims = append(claims, claim)
		}
	}
	sort.Strings(claims)
	conflicts := make([]Conflict, 0, len(claims))
	for _, claim := range claims {
		valueNames := make([]string, 0, len(values[claim]))
		for value := range values[claim] {
			valueNames = append(valueNames, value)
		}
		sort.Strings(valueNames)
		conflict := Conflict{Claim: claim, Values: []ConflictValue{}}
		for _, value := range valueNames {
			conflict.Values = append(conflict.Values, values[claim][value])
		}
		conflicts = append(conflicts, conflict)
	}
	return conflicts
}

func addUsage(total, current llm.Usage) llm.Usage {
	total.PromptTokens += current.PromptTokens
	total.CompletionTokens += current.CompletionTokens
	total.TotalTokens += current.TotalTokens
	return total
}
