package multiagent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go-ai-agent/internal/llm"
)

type RouteSource string

const (
	RouteByRule     RouteSource = "rule"
	RouteByModel    RouteSource = "model"
	RouteByFallback RouteSource = "fallback"
)

type Rule struct {
	Expert   string
	Keywords []string
	Reason   string
}

type Classification struct {
	Expert string
	Usage  llm.Usage
}

type Classifier interface {
	Classify(context.Context, string, []string) (Classification, error)
}

type RouterConfig struct {
	Experts    []string
	Rules      []Rule
	Fallback   string
	Classifier Classifier
}

type RouteDecision struct {
	Expert string
	Source RouteSource
	Reason string
	Usage  llm.Usage
}

type Router struct {
	experts    []string
	allowed    map[string]bool
	rules      []Rule
	fallback   string
	classifier Classifier
}

func NewRouter(config RouterConfig) (*Router, error) {
	if len(config.Experts) == 0 {
		return nil, errors.New("at least one expert is required")
	}
	router := &Router{
		experts: append([]string(nil), config.Experts...), allowed: map[string]bool{},
		rules: make([]Rule, len(config.Rules)), fallback: config.Fallback,
		classifier: config.Classifier,
	}
	for i, rule := range config.Rules {
		rule.Keywords = append([]string(nil), rule.Keywords...)
		router.rules[i] = rule
	}
	for _, expert := range router.experts {
		if strings.TrimSpace(expert) == "" || router.allowed[expert] {
			return nil, fmt.Errorf("invalid or duplicate expert %q", expert)
		}
		router.allowed[expert] = true
	}
	if router.fallback != "" && !router.allowed[router.fallback] {
		return nil, fmt.Errorf("unknown fallback expert %q", router.fallback)
	}
	for _, rule := range router.rules {
		hasKeyword := false
		for _, keyword := range rule.Keywords {
			hasKeyword = hasKeyword || keyword != ""
		}
		if !router.allowed[rule.Expert] || !hasKeyword {
			return nil, fmt.Errorf("invalid route rule for expert %q", rule.Expert)
		}
	}
	return router, nil
}

func (r *Router) Route(ctx context.Context, input string) (RouteDecision, error) {
	if strings.TrimSpace(input) == "" {
		return RouteDecision{}, errors.New("route input is required")
	}
	normalized := strings.ToLower(input)
	for _, rule := range r.rules {
		for _, keyword := range rule.Keywords {
			if keyword != "" && strings.Contains(normalized, strings.ToLower(keyword)) {
				reason := rule.Reason
				if reason == "" {
					reason = "matched keyword: " + keyword
				}
				return RouteDecision{Expert: rule.Expert, Source: RouteByRule, Reason: reason}, nil
			}
		}
	}
	if r.classifier != nil {
		classification, err := r.classifier.Classify(ctx, input, append([]string(nil), r.experts...))
		if err != nil {
			return RouteDecision{}, fmt.Errorf("model route: %w", err)
		}
		if !r.allowed[classification.Expert] {
			return RouteDecision{}, fmt.Errorf("model selected unknown expert %q", classification.Expert)
		}
		return RouteDecision{
			Expert: classification.Expert, Source: RouteByModel,
			Reason: "model classified unmatched input", Usage: classification.Usage,
		}, nil
	}
	if r.fallback != "" {
		return RouteDecision{
			Expert: r.fallback, Source: RouteByFallback, Reason: "no rule or model classifier matched",
		}, nil
	}
	return RouteDecision{}, errors.New("no deterministic route matched and no classifier or fallback configured")
}

type ModelClassifier struct {
	model     llm.ChatModel
	modelName string
}

func NewModelClassifier(model llm.ChatModel, modelName string) *ModelClassifier {
	return &ModelClassifier{model: model, modelName: modelName}
}

func (c *ModelClassifier) Classify(
	ctx context.Context,
	input string,
	experts []string,
) (Classification, error) {
	if c.model == nil {
		return Classification{}, errors.New("route model is required")
	}
	response, err := c.model.Chat(ctx, llm.ChatRequest{
		Model: c.modelName,
		Messages: []llm.Message{
			{Role: llm.RoleSystem, Content: "你是路由器。只输出 JSON {\"expert\":\"...\"}，专家必须在允许列表中。"},
			{Role: llm.RoleUser, Content: fmt.Sprintf("允许专家：%s\n任务：%s", strings.Join(experts, ", "), input)},
		},
	})
	if err != nil {
		return Classification{}, err
	}
	var payload struct {
		Expert string `json:"expert"`
	}
	if err := decodeStrictJSON(response.Message.Content, &payload); err != nil {
		return Classification{}, fmt.Errorf("invalid model route JSON: %w", err)
	}
	return Classification{Expert: payload.Expert, Usage: response.Usage}, nil
}
