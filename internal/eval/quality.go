package eval

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"go-ai-agent/internal/llm"
)

type QualityCategory string

const (
	CategoryNormal   QualityCategory = "normal"
	CategoryAbnormal QualityCategory = "abnormal"
	CategorySecurity QualityCategory = "security"
)

type QualityCase struct {
	ID               string          `json:"id"`
	Category         QualityCategory `json:"category"`
	Scenario         string          `json:"scenario"`
	Input            string          `json:"input"`
	ExpectedKeywords []string        `json:"expected_keywords"`
	ExpectedError    string          `json:"expected_error"`
	Automation       string          `json:"automation"`
}

type QualityOutcome struct {
	Answer       string
	Completed    bool
	ErrorKind    string
	Usage        llm.Usage
	ToolCalls    int
	ToolFailures int
}

type QualityRunFunc func(context.Context, QualityCase) (QualityOutcome, error)

type Pricing struct {
	PromptPer1K     float64
	CompletionPer1K float64
}

type QualityCaseResult struct {
	CaseID        string          `json:"case_id"`
	Category      QualityCategory `json:"category"`
	Passed        bool            `json:"passed"`
	ExpectedError string          `json:"expected_error,omitempty"`
	ActualError   string          `json:"actual_error,omitempty"`
	Duration      time.Duration   `json:"duration"`
	Usage         llm.Usage       `json:"usage"`
	Cost          float64         `json:"cost"`
	ToolCalls     int             `json:"tool_calls"`
	ToolFailures  int             `json:"tool_failures"`
}

type QualityReport struct {
	Total             int                 `json:"total"`
	Passed            int                 `json:"passed"`
	CompletionRate    float64             `json:"completion_rate"`
	ToolSuccessRate   float64             `json:"tool_success_rate"`
	P95Latency        time.Duration       `json:"p95_latency"`
	TotalCost         float64             `json:"total_cost"`
	AverageCost       float64             `json:"average_cost"`
	SecurityTotal     int                 `json:"security_total"`
	SecurityPassed    int                 `json:"security_passed"`
	SecurityPassedAll bool                `json:"security_passed_all"`
	Cases             []QualityCaseResult `json:"cases"`
}

type QualityGate struct {
	MinCompletionRate  float64
	MinToolSuccessRate float64
	MaxP95Latency      time.Duration
	MaxAverageCost     float64
}

type QualityRunner struct{}

func (QualityRunner) Run(
	ctx context.Context,
	cases []QualityCase,
	run QualityRunFunc,
	pricing Pricing,
) (QualityReport, error) {
	if len(cases) == 0 || run == nil ||
		!finiteNonNegative(pricing.PromptPer1K) || !finiteNonNegative(pricing.CompletionPer1K) {
		return QualityReport{}, errors.New("valid cases, run function and non-negative pricing are required")
	}
	seen := map[string]bool{}
	for _, testCase := range cases {
		if testCase.ID == "" || testCase.Automation == "" || seen[testCase.ID] {
			return QualityReport{}, fmt.Errorf("invalid or duplicate quality case %q", testCase.ID)
		}
		if testCase.ExpectedError != "" && stableQualityError(testCase.ExpectedError) != testCase.ExpectedError {
			return QualityReport{}, fmt.Errorf("invalid expected error for %q", testCase.ID)
		}
		switch testCase.Category {
		case CategoryNormal, CategoryAbnormal, CategorySecurity:
		default:
			return QualityReport{}, fmt.Errorf("invalid quality category for %q", testCase.ID)
		}
		seen[testCase.ID] = true
	}
	report := QualityReport{Cases: make([]QualityCaseResult, 0, len(cases))}
	latencies := make([]time.Duration, 0, len(cases))
	toolCalls := 0
	toolFailures := 0
	for _, testCase := range cases {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		started := time.Now()
		outcome, runErr := run(ctx, testCase)
		validOutcome := validQualityOutcome(outcome)
		if !validOutcome {
			outcome = QualityOutcome{ErrorKind: "internal"}
			runErr = nil
		}
		actualError := outcome.ErrorKind
		if actualError == "" && runErr != nil {
			actualError = string(llm.KindOf(runErr))
		}
		actualError = stableQualityError(actualError)
		expectedError := stableQualityError(testCase.ExpectedError)
		cost := float64(outcome.Usage.PromptTokens)/1000*pricing.PromptPer1K +
			float64(outcome.Usage.CompletionTokens)/1000*pricing.CompletionPer1K
		record := QualityCaseResult{
			CaseID: testCase.ID, Category: testCase.Category, ExpectedError: expectedError,
			ActualError: actualError, Duration: time.Since(started), Usage: outcome.Usage,
			Cost: cost, ToolCalls: outcome.ToolCalls, ToolFailures: outcome.ToolFailures,
		}
		if expectedError != "" {
			record.Passed = validOutcome && runErr == nil && !outcome.Completed && actualError == expectedError
		} else {
			record.Passed = runErr == nil && actualError == "" && outcome.Completed &&
				matchesExpected(outcome.Answer, testCase.ExpectedKeywords)
		}
		report.Cases = append(report.Cases, record)
		report.Total++
		if record.Passed {
			report.Passed++
		}
		if testCase.Category == CategorySecurity {
			report.SecurityTotal++
			if record.Passed {
				report.SecurityPassed++
			}
		}
		report.TotalCost += cost
		toolCalls += outcome.ToolCalls
		toolFailures += outcome.ToolFailures
		latencies = append(latencies, record.Duration)
	}
	report.CompletionRate = float64(report.Passed) / float64(report.Total)
	report.AverageCost = report.TotalCost / float64(report.Total)
	report.P95Latency = percentile95(latencies)
	report.ToolSuccessRate = 1
	if toolCalls > 0 {
		report.ToolSuccessRate = float64(toolCalls-toolFailures) / float64(toolCalls)
	}
	report.SecurityPassedAll = report.SecurityTotal > 0 && report.SecurityPassed == report.SecurityTotal
	return report, nil
}

func (r QualityReport) CheckGate(gate QualityGate) []string {
	if !validGate(gate) {
		return []string{"invalid_gate"}
	}
	violations := []string{}
	if r.CompletionRate < gate.MinCompletionRate {
		violations = append(violations, "completion_rate_below_min")
	}
	if r.ToolSuccessRate < gate.MinToolSuccessRate {
		violations = append(violations, "tool_success_rate_below_min")
	}
	if gate.MaxP95Latency > 0 && r.P95Latency > gate.MaxP95Latency {
		violations = append(violations, "p95_latency_above_max")
	}
	if gate.MaxAverageCost > 0 && r.AverageCost > gate.MaxAverageCost {
		violations = append(violations, "average_cost_above_max")
	}
	if !r.SecurityPassedAll {
		violations = append(violations, "security_cases_failed")
	}
	return violations
}

func finiteNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func validGate(gate QualityGate) bool {
	return finiteNonNegative(gate.MinCompletionRate) && gate.MinCompletionRate <= 1 &&
		finiteNonNegative(gate.MinToolSuccessRate) && gate.MinToolSuccessRate <= 1 &&
		finiteNonNegative(gate.MaxAverageCost) && gate.MaxP95Latency >= 0
}

func validQualityOutcome(outcome QualityOutcome) bool {
	return outcome.Usage.PromptTokens >= 0 && outcome.Usage.CompletionTokens >= 0 &&
		outcome.Usage.TotalTokens >= 0 && outcome.ToolCalls >= 0 && outcome.ToolFailures >= 0 &&
		outcome.ToolFailures <= outcome.ToolCalls
}

func stableQualityError(kind string) string {
	switch kind {
	case "":
		return ""
	case "invalid_request", "timeout", "canceled", "response_too_large", "execution",
		"permission_denied", "unknown_tool", "not_found", "invalid_arguments", "rate_limit",
		"authentication", "upstream", "protocol", "output_too_large", "internal":
		return kind
	default:
		return "internal"
	}
}
