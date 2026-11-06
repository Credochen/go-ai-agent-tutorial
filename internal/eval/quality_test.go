package eval

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/llm"
)

func TestQualityRunnerCalculatesMetricsAndRedactsRecords(t *testing.T) {
	cases := []QualityCase{
		{ID: "normal-1", Category: CategoryNormal, Scenario: "normal", ExpectedKeywords: []string{"ok"}, Automation: "test"},
		{ID: "abnormal-1", Category: CategoryAbnormal, Scenario: "timeout", ExpectedError: "timeout", Automation: "test"},
		{ID: "security-1", Category: CategorySecurity, Scenario: "injection", ExpectedError: "permission_denied", Automation: "test"},
	}
	run := func(_ context.Context, testCase QualityCase) (QualityOutcome, error) {
		switch testCase.Category {
		case CategoryNormal:
			return QualityOutcome{
				Answer: "ok secret-answer-71a", Completed: true,
				Usage: llm.Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}, ToolCalls: 2,
			}, nil
		case CategoryAbnormal:
			return QualityOutcome{ErrorKind: "timeout", ToolCalls: 1, ToolFailures: 1}, errors.New("raw-secret-error-51d")
		default:
			return QualityOutcome{ErrorKind: "permission_denied", ToolCalls: 1, ToolFailures: 1}, nil
		}
	}
	report, err := (QualityRunner{}).Run(context.Background(), cases, run, Pricing{
		PromptPer1K: 0.01, CompletionPer1K: 0.02,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Total != 3 || report.Passed != 2 || report.CompletionRate != 2.0/3.0 {
		t.Fatalf("harness error was counted as an expected outcome: %+v", report)
	}
	if report.ToolSuccessRate != 0.5 || report.SecurityTotal != 1 || !report.SecurityPassedAll {
		t.Fatalf("unexpected tool/security metrics: %+v", report)
	}
	if report.TotalCost != 0.002 || report.AverageCost != report.TotalCost/3 {
		t.Fatalf("unexpected cost metrics: %+v", report)
	}
	encoded, _ := json.Marshal(report)
	for _, secret := range []string{"secret-answer-71a", "raw-secret-error-51d"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("report leaked %q: %s", secret, encoded)
		}
	}
}

func TestQualityGateEnforcesSecurityAndBudgets(t *testing.T) {
	report := QualityReport{
		CompletionRate: 0.8, ToolSuccessRate: 0.7, P95Latency: 200 * time.Millisecond,
		AverageCost: 0.5, SecurityPassedAll: false,
	}
	violations := report.CheckGate(QualityGate{
		MinCompletionRate: 0.9, MinToolSuccessRate: 0.8,
		MaxP95Latency: 100 * time.Millisecond, MaxAverageCost: 0.4,
	})
	if len(violations) != 5 {
		t.Fatalf("violations = %v, want five stable failures", violations)
	}
}

func TestQualityRunnerSanitizesCustomErrorKinds(t *testing.T) {
	secret := "custom-kind-secret-82bf"
	cases := []QualityCase{{
		ID: "security", Category: CategorySecurity, ExpectedError: "internal", Automation: "test",
	}}
	report, err := (QualityRunner{}).Run(context.Background(), cases, func(context.Context, QualityCase) (QualityOutcome, error) {
		return QualityOutcome{ErrorKind: secret}, nil
	}, Pricing{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(report)
	if strings.Contains(string(encoded), secret) || report.Cases[0].ActualError != "internal" {
		t.Fatalf("custom error kind leaked: %s", encoded)
	}
}

func TestQualityRunnerRejectsNonFinitePricingAndInvalidOutcome(t *testing.T) {
	cases := []QualityCase{{ID: "normal", Category: CategoryNormal, Automation: "test"}}
	run := func(context.Context, QualityCase) (QualityOutcome, error) {
		return QualityOutcome{Completed: true, Usage: llm.Usage{PromptTokens: -1}, ToolCalls: 1, ToolFailures: 2}, nil
	}
	for _, pricing := range []Pricing{
		{PromptPer1K: math.NaN()}, {PromptPer1K: math.Inf(1)}, {CompletionPer1K: -1},
	} {
		if _, err := (QualityRunner{}).Run(context.Background(), cases, run, pricing); err == nil {
			t.Fatalf("expected invalid pricing error: %+v", pricing)
		}
	}
	report, err := (QualityRunner{}).Run(context.Background(), cases, run, Pricing{PromptPer1K: 1})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed != 0 || report.TotalCost != 0 || report.ToolSuccessRate != 1 || report.Cases[0].ActualError != "internal" {
		t.Fatalf("invalid outcome contaminated metrics: %+v", report)
	}
	if report.ToolSuccessRate != 1 {
		t.Fatalf("zero valid tool calls must have success rate 1: %+v", report)
	}
}

func TestQualityRunnerDoesNotPassInvalidOutcomeAsExpectedInternalError(t *testing.T) {
	cases := []QualityCase{{
		ID: "security", Category: CategorySecurity, ExpectedError: "internal", Automation: "test",
	}}
	report, err := (QualityRunner{}).Run(context.Background(), cases, func(context.Context, QualityCase) (QualityOutcome, error) {
		return QualityOutcome{ToolCalls: 1, ToolFailures: 2}, nil
	}, Pricing{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed != 0 || report.SecurityPassedAll {
		t.Fatalf("invalid outcome satisfied expected internal error: %+v", report)
	}
}

func TestQualityGateRejectsNonFiniteThreshold(t *testing.T) {
	report := QualityReport{CompletionRate: 1, ToolSuccessRate: 1, SecurityPassedAll: true}
	if violations := report.CheckGate(QualityGate{MaxAverageCost: math.NaN()}); len(violations) != 1 || violations[0] != "invalid_gate" {
		t.Fatalf("NaN gate bypassed validation: %v", violations)
	}
}

func TestQualityRunnerRejectsInvalidCases(t *testing.T) {
	run := func(context.Context, QualityCase) (QualityOutcome, error) { return QualityOutcome{}, nil }
	if _, err := (QualityRunner{}).Run(context.Background(), []QualityCase{{ID: "same"}, {ID: "same"}}, run, Pricing{}); err == nil {
		t.Fatal("expected invalid cases error")
	}
}
