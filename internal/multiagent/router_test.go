package multiagent

import (
	"context"
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
)

func TestRouterPrefersDeterministicRule(t *testing.T) {
	classifier := &classifierStub{classification: Classification{Expert: "reviewer"}}
	router, err := NewRouter(RouterConfig{
		Experts:  []string{"analyst", "reviewer"},
		Rules:    []Rule{{Expert: "analyst", Keywords: []string{"需求"}, Reason: "requirement keyword"}},
		Fallback: "reviewer", Classifier: classifier,
	})
	if err != nil {
		t.Fatal(err)
	}

	decision, err := router.Route(context.Background(), "分析登录需求")
	if err != nil {
		t.Fatal(err)
	}
	if decision.Expert != "analyst" || decision.Source != RouteByRule {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	if classifier.calls != 0 {
		t.Fatal("model classifier must not run after a rule match")
	}
}

func TestRouterUsesModelThenFallback(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: `{"expert":"tester"}`},
		Usage:   llm.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
	}})
	router, err := NewRouter(RouterConfig{
		Experts: []string{"analyst", "tester"}, Fallback: "analyst",
		Classifier: NewModelClassifier(model, "mock-model"),
	})
	if err != nil {
		t.Fatal(err)
	}
	decision, err := router.Route(context.Background(), "没有规则命中")
	if err != nil {
		t.Fatal(err)
	}
	expectedUsage := llm.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
	if decision.Expert != "tester" || decision.Source != RouteByModel || decision.Usage != expectedUsage {
		t.Fatalf("unexpected model route: %+v", decision)
	}

	fallback, err := NewRouter(RouterConfig{Experts: []string{"analyst"}, Fallback: "analyst"})
	if err != nil {
		t.Fatal(err)
	}
	decision, err = fallback.Route(context.Background(), "没有规则命中")
	if err != nil {
		t.Fatal(err)
	}
	if decision.Source != RouteByFallback || decision.Expert != "analyst" {
		t.Fatalf("unexpected fallback: %+v", decision)
	}
}

func TestModelClassifierRejectsInvalidJSON(t *testing.T) {
	for _, content := range []string{
		`{"expert":"analyst","extra":true}`,
		`{"expert":"analyst"}{}`,
		`not-json`,
	} {
		model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
			Message: llm.Message{Role: llm.RoleAssistant, Content: content},
		}})
		classifier := NewModelClassifier(model, "mock-model")
		if _, err := classifier.Classify(context.Background(), "任务", []string{"analyst"}); err == nil {
			t.Fatalf("expected invalid JSON error for %q", content)
		}
	}
}

func TestRouterRejectsUnknownModelExpert(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: `{"expert":"unknown"}`},
	}})
	router, err := NewRouter(RouterConfig{
		Experts: []string{"analyst"}, Classifier: NewModelClassifier(model, "mock-model"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Route(context.Background(), "任意任务"); err == nil {
		t.Fatal("expected unknown expert error")
	}
}

func TestRouterSnapshotsRuleKeywords(t *testing.T) {
	keywords := []string{"需求"}
	router, err := NewRouter(RouterConfig{
		Experts: []string{"analyst"}, Rules: []Rule{{Expert: "analyst", Keywords: keywords}},
	})
	if err != nil {
		t.Fatal(err)
	}
	keywords[0] = "已修改"
	decision, err := router.Route(context.Background(), "分析需求")
	if err != nil {
		t.Fatal(err)
	}
	if decision.Source != RouteByRule {
		t.Fatal("router must own an immutable snapshot of rule keywords")
	}
}

func TestRouterRejectsEmptyOnlyKeywords(t *testing.T) {
	_, err := NewRouter(RouterConfig{
		Experts: []string{"analyst"}, Rules: []Rule{{Expert: "analyst", Keywords: []string{""}}},
	})
	if err == nil {
		t.Fatal("expected empty-only keywords to be rejected")
	}
}

type classifierStub struct {
	classification Classification
	calls          int
}

func (s *classifierStub) Classify(context.Context, string, []string) (Classification, error) {
	s.calls++
	return s.classification, nil
}
