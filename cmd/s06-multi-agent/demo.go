package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/config"
	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/multiagent"
	"go-ai-agent/internal/tools"
)

const repositoryPermission = "repo:read"

type demoRuntime struct {
	config config.Config
}

func (r demoRuntime) runSingle(ctx context.Context, task eval.AgentTask) (eval.AgentOutcome, error) {
	model, err := r.singleModel(task)
	if err != nil {
		return eval.AgentOutcome{}, err
	}
	loop := agent.NewLoop(model, tools.NewRegistry(0, 0, nil), r.config.Model, agent.Budget{
		MaxSteps: 4, MaxTokens: 1000, MaxDuration: 30 * time.Second,
	})
	result, err := loop.Run(ctx, []llm.Message{
		{Role: llm.RoleSystem, Content: "你是单 Agent 研发助手。直接给出答案，不调用其他 Agent。"},
		{Role: llm.RoleUser, Content: task.Input},
	})
	outcome := eval.AgentOutcome{
		Answer: result.Answer, Completed: result.Status == agent.StatusCompleted, Usage: result.Usage,
	}
	return outcome, err
}

func (r demoRuntime) runMulti(ctx context.Context, task eval.AgentTask) (eval.AgentOutcome, error) {
	result, err := r.collaborate(ctx, task)
	return eval.AgentOutcome{
		Answer: result.Answer, Completed: result.Status == multiagent.StatusCompleted,
		Usage: result.Usage, ToolCalls: result.ToolCalls, ToolFailures: result.ToolFailures,
		HumanCorrections: result.HumanCorrections,
	}, err
}

func (r demoRuntime) collaborate(ctx context.Context, task eval.AgentTask) (multiagent.Result, error) {
	experts, err := r.experts(task)
	if err != nil {
		return multiagent.Result{}, err
	}
	router, err := multiagent.NewRouter(multiagent.RouterConfig{
		Experts: []string{"requirements", "code", "tester", "reviewer"},
		Rules: []multiagent.Rule{
			{Expert: "requirements", Keywords: []string{"冲突"}, Reason: "冲突先由分析专家整理证据"},
			{Expert: "requirements", Keywords: []string{"需求", "验收"}, Reason: "需求与验收关键词"},
			{Expert: "code", Keywords: []string{"代码", "仓库"}, Reason: "代码影响分析关键词"},
			{Expert: "tester", Keywords: []string{"测试"}, Reason: "测试设计关键词"},
			{Expert: "reviewer", Keywords: []string{"review", "风险"}, Reason: "Review 与风险关键词"},
		},
		Fallback: "requirements",
	})
	if err != nil {
		return multiagent.Result{}, err
	}
	supervisor, err := multiagent.NewSupervisor(multiagent.SupervisorConfig{
		Experts: experts, Router: router,
		Budget: multiagent.Budget{
			MaxTokens: 2000, MaxSteps: 20, MaxDuration: 30 * time.Second, MaxHandoffs: 3,
		},
		Adjudicator: staticAdjudicator{},
	})
	if err != nil {
		return multiagent.Result{}, err
	}
	ctx = identity.NewContext(ctx, identity.Identity{
		Subject: "multi-agent-demo", TenantID: "demo-tenant",
		Permissions: map[string]bool{repositoryPermission: true},
	})
	return supervisor.Run(ctx, multiagent.Task{ID: task.ID, Input: task.Input})
}

func (r demoRuntime) singleModel(task eval.AgentTask) (llm.ChatModel, error) {
	if r.config.Provider != config.ProviderMock {
		return r.realModel()
	}
	return mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: singleAnswer(task)},
		Usage:   llm.Usage{PromptTokens: 12, CompletionTokens: 8, TotalTokens: 20},
	}}), nil
}

func singleAnswer(task eval.AgentTask) string {
	switch {
	case strings.HasPrefix(task.ID, "mixed-"):
		return "仅给出验收标准，其余事项待补充。"
	case strings.HasPrefix(task.ID, "conflict-"):
		return "直接采用第一位专家的结论。"
	case strings.HasPrefix(task.ID, "code-"):
		return "已完成影响范围分析。"
	case strings.HasPrefix(task.ID, "test-"):
		return "已给出测试矩阵。"
	case strings.HasPrefix(task.ID, "review-"):
		return "已列出风险证据。"
	default:
		return "已给出验收标准。"
	}
}

func (r demoRuntime) experts(task eval.AgentTask) ([]*multiagent.Expert, error) {
	names := []string{"requirements", "code", "tester", "reviewer"}
	experts := make([]*multiagent.Expert, 0, len(names))
	for _, name := range names {
		if r.config.Provider == config.ProviderMock {
			expert, err := newMockExpert(name, task)
			if err != nil {
				return nil, err
			}
			experts = append(experts, expert)
			continue
		}
		model, err := r.realModel()
		if err != nil {
			return nil, err
		}
		expert, err := newDemoExpert(name, model, r.config.Model)
		if err != nil {
			return nil, err
		}
		experts = append(experts, expert)
	}
	return experts, nil
}

func (r demoRuntime) realModel() (llm.ChatModel, error) {
	return openai.NewClient(openai.Config{
		BaseURL: r.config.BaseURL, APIKey: r.config.APIKey, Model: r.config.Model,
		Timeout: r.config.Timeout, MaxRetries: r.config.MaxRetries,
	})
}

func newMockExpert(name string, task eval.AgentTask) (*multiagent.Expert, error) {
	steps := []mock.ChatStep{}
	if name == "code" {
		arguments, err := json.Marshal(map[string]string{"query": task.Input})
		if err != nil {
			return nil, err
		}
		steps = append(steps, mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{
				ID: task.ID + "-repository", Type: "function",
				Function: llm.FunctionCall{Name: "repository_search", Arguments: string(arguments)},
			}}},
			Usage: llm.Usage{PromptTokens: 2, CompletionTokens: 2, TotalTokens: 4},
		}})
	}
	content, err := mockHandoff(name, task)
	if err != nil {
		return nil, err
	}
	steps = append(steps, mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: content},
		Usage:   llm.Usage{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6},
	}})
	return newDemoExpert(name, mock.NewChatModel(steps...), "mock-model")
}

func newDemoExpert(name string, model llm.ChatModel, modelName string) (*multiagent.Expert, error) {
	registry := tools.NewRegistry(2*time.Second, 4096, nil)
	if name == "code" {
		if err := registry.Register(repositoryTool{}, repositoryPermission); err != nil {
			return nil, err
		}
	}
	prompts := map[string]string{
		"requirements": "你负责需求分析和验收标准。混合研发任务交给 code，冲突时保留相反证据。",
		"code":         "你负责只读代码影响分析。混合任务交给 tester；简单代码任务直接完成。",
		"tester":       "你负责测试矩阵。混合任务交给 reviewer；独立测试任务直接完成。",
		"reviewer":     "你负责 Review、证据冲突检查和最终结论。不得执行写操作。",
	}
	return multiagent.NewExpert(multiagent.ExpertConfig{
		Name: name, SystemPrompt: prompts[name], Model: model, ModelName: modelName,
		Registry: registry, Budget: agent.Budget{MaxSteps: 3, MaxTokens: 500, MaxDuration: 10 * time.Second},
	})
}

func mockHandoff(name string, task eval.AgentTask) (string, error) {
	mixed := strings.HasPrefix(task.ID, "mixed-") || strings.HasPrefix(task.ID, "demo-")
	conflict := strings.HasPrefix(task.ID, "conflict-")
	handoff := multiagent.Handoff{
		Status: multiagent.StatusCompleted, Evidence: []multiagent.Evidence{},
		Confidence: 0.9, Artifacts: []string{name + ".json"}, NextAction: "归档结构化结果",
	}
	switch {
	case conflict && name == "requirements":
		handoff.Status = multiagent.StatusHandoff
		handoff.NextExpert = "reviewer"
		handoff.NextAction = "由 Reviewer 复核相反证据"
		handoff.Evidence = []multiagent.Evidence{{Claim: "decision", Value: "accept", Source: "analysis"}}
	case conflict && name == "reviewer":
		handoff.Answer = "Reviewer 给出相反结论"
		handoff.Evidence = []multiagent.Evidence{{Claim: "decision", Value: "reject", Source: "review"}}
	case mixed && name == "requirements":
		handoff.Status = multiagent.StatusHandoff
		handoff.NextExpert = "code"
		handoff.NextAction = "继续只读代码影响分析"
		handoff.Evidence = []multiagent.Evidence{{Claim: "acceptance", Value: "defined", Source: "requirements"}}
	case mixed && name == "code":
		handoff.Status = multiagent.StatusHandoff
		handoff.NextExpert = "tester"
		handoff.NextAction = "根据影响范围设计测试"
		handoff.Evidence = []multiagent.Evidence{{Claim: "impact", Value: "located", Source: "repository_search"}}
	case mixed && name == "tester":
		handoff.Status = multiagent.StatusHandoff
		handoff.NextExpert = "reviewer"
		handoff.NextAction = "执行最终证据 Review"
		handoff.Evidence = []multiagent.Evidence{{Claim: "tests", Value: "designed", Source: "tester"}}
	case mixed && name == "reviewer":
		handoff.Answer = "验收标准、影响范围、测试矩阵与风险审查均已完成。"
	default:
		answers := map[string]string{
			"requirements": "验收标准已明确，包含正常、边界和异常路径。",
			"code":         "影响范围已定位到相关代码与调用方。",
			"tester":       "测试矩阵覆盖正常、边界、超时和权限场景。",
			"reviewer":     "风险审查完成，风险证据已关联到具体改动。",
		}
		handoff.Answer = answers[name]
		handoff.Evidence = []multiagent.Evidence{{Claim: name, Value: "completed", Source: name}}
	}
	raw, err := json.Marshal(handoff)
	return string(raw), err
}

type repositoryTool struct{}

func (repositoryTool) Name() string { return "repository_search" }
func (repositoryTool) Description() string {
	return "只读检索模拟仓库，不访问真实代码服务"
}
func (repositoryTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object","properties":{"query":{"type":"string"}},"required":["query"]
	}`)
}
func (repositoryTool) ReadOnly() bool { return true }
func (repositoryTool) Execute(_ context.Context, raw json.RawMessage) (any, error) {
	var input struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Query) == "" {
		return nil, errors.New("repository query is required")
	}
	if strings.Contains(input.Query, "鉴权") {
		return nil, errors.New("simulated repository timeout")
	}
	return map[string]any{
		"files": []string{"internal/example.go"}, "query": input.Query, "simulated": true,
	}, nil
}

type staticAdjudicator struct{}

func (staticAdjudicator) Adjudicate(ctx context.Context, _ multiagent.AdjudicationRequest) (multiagent.Adjudication, error) {
	if err := ctx.Err(); err != nil {
		return multiagent.Adjudication{}, err
	}
	return multiagent.Adjudication{
		Answer: "人工裁决：保留双方证据，采用保守方案并补充复核。", Corrected: true, Reason: "offline simulated human decision",
	}, nil
}
