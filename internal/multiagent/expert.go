package multiagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/tools"
)

const defaultMaxOutputBytes = 64 << 10

const handoffOutputConstraint = `最终回答只能是一个 JSON 对象，不要输出 Markdown 代码块。
必须包含 status/evidence/confidence/artifacts/next_action。
status 只能是 completed、handoff、needs_human、failed。
evidence 是 {"claim":"...","value":"...","source":"..."} 数组，artifacts 是字符串数组。
confidence 必须在 0 到 1 之间。status=handoff 时必须给出 next_expert。
status=completed 时必须给出 answer。不得自行填写 agent 字段。`

type Task struct {
	ID    string `json:"id"`
	Input string `json:"input"`
}

type ExpertConfig struct {
	Name           string
	SystemPrompt   string
	Model          llm.ChatModel
	ModelName      string
	Registry       *tools.Registry
	Budget         agent.Budget
	MaxOutputBytes int
}

type Expert struct {
	name           string
	systemPrompt   string
	model          llm.ChatModel
	modelName      string
	registry       *tools.Registry
	budget         agent.Budget
	maxOutputBytes int
}

func NewExpert(config ExpertConfig) (*Expert, error) {
	if strings.TrimSpace(config.Name) == "" || strings.TrimSpace(config.SystemPrompt) == "" {
		return nil, errors.New("expert name and system prompt are required")
	}
	if config.Model == nil || config.Registry == nil {
		return nil, errors.New("expert model and registry are required")
	}
	if config.MaxOutputBytes <= 0 {
		config.MaxOutputBytes = defaultMaxOutputBytes
	}
	return &Expert{
		name: config.Name, systemPrompt: config.SystemPrompt, model: config.Model,
		modelName: config.ModelName, registry: config.Registry, budget: config.Budget,
		maxOutputBytes: config.MaxOutputBytes,
	}, nil
}

func (e *Expert) Name() string {
	return e.name
}

func (e *Expert) Run(
	ctx context.Context,
	task Task,
	history []Handoff,
	override agent.Budget,
) (Handoff, agent.Result, error) {
	budget := e.effectiveBudget(override)
	loop := agent.NewLoop(e.model, e.registry, e.modelName, budget)
	if history == nil {
		history = []Handoff{}
	}
	input, err := json.Marshal(struct {
		Task     Task      `json:"task"`
		Handoffs []Handoff `json:"handoffs"`
	}{Task: task, Handoffs: history})
	if err != nil {
		return Handoff{}, agent.Result{}, fmt.Errorf("encode expert input: %w", err)
	}
	result, err := loop.Run(ctx, []llm.Message{
		{Role: llm.RoleSystem, Content: e.systemPrompt + "\n" + handoffOutputConstraint},
		{Role: llm.RoleUser, Content: string(input)},
	})
	if err != nil || result.Status != agent.StatusCompleted {
		return Handoff{}, result, err
	}
	if len(result.Answer) > e.maxOutputBytes {
		return Handoff{}, result, fmt.Errorf("expert %s output exceeds %d bytes", e.name, e.maxOutputBytes)
	}
	handoff, err := DecodeHandoff(result.Answer)
	if err != nil {
		return Handoff{}, result, fmt.Errorf("expert %s invalid handoff: %w", e.name, err)
	}
	return handoff, result, nil
}

func (e *Expert) effectiveBudget(override agent.Budget) agent.Budget {
	if override.MaxSteps <= 0 {
		override.MaxSteps = e.budget.MaxSteps
	}
	if override.MaxTokens <= 0 {
		override.MaxTokens = e.budget.MaxTokens
	}
	if override.MaxDuration <= 0 {
		override.MaxDuration = e.budget.MaxDuration
	}
	return override
}
