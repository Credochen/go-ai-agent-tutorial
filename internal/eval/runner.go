package eval

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go-ai-agent/internal/llm"
)

type AgentTask struct {
	ID               string   `json:"id"`
	Input            string   `json:"input"`
	ExpectedKeywords []string `json:"expected_keywords"`
}

type AgentOutcome struct {
	Answer           string
	Completed        bool
	Usage            llm.Usage
	ToolCalls        int
	ToolFailures     int
	HumanCorrections int
}

type AgentRunFunc func(context.Context, AgentTask) (AgentOutcome, error)

type AgentRunRecord struct {
	TaskID           string        `json:"task_id"`
	Answer           string        `json:"answer,omitempty"`
	Completed        bool          `json:"completed"`
	Error            string        `json:"error,omitempty"`
	Duration         time.Duration `json:"duration"`
	Usage            llm.Usage     `json:"usage"`
	ToolCalls        int           `json:"tool_calls"`
	ToolFailures     int           `json:"tool_failures"`
	HumanCorrections int           `json:"human_corrections"`
}

type AgentMetrics struct {
	Total               int           `json:"total"`
	Completed           int           `json:"completed"`
	CompletionRate      float64       `json:"completion_rate"`
	HumanCorrectionRate float64       `json:"human_correction_rate"`
	P95Latency          time.Duration `json:"p95_latency"`
	TokenUsage          llm.Usage     `json:"token_usage"`
	ToolCalls           int           `json:"tool_calls"`
	ToolFailures        int           `json:"tool_failures"`
	ToolFailureRate     float64       `json:"tool_failure_rate"`
}

type AgentComparisonReport struct {
	Single     AgentMetrics     `json:"single"`
	Multi      AgentMetrics     `json:"multi"`
	SingleRuns []AgentRunRecord `json:"single_runs"`
	MultiRuns  []AgentRunRecord `json:"multi_runs"`
}

type Runner struct{}

func (Runner) Compare(
	ctx context.Context,
	tasks []AgentTask,
	single AgentRunFunc,
	multi AgentRunFunc,
) (AgentComparisonReport, error) {
	if len(tasks) == 0 || single == nil || multi == nil {
		return AgentComparisonReport{}, errors.New("tasks and both agent run functions are required")
	}
	seen := map[string]bool{}
	for _, task := range tasks {
		if strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.Input) == "" || seen[task.ID] {
			return AgentComparisonReport{}, fmt.Errorf("invalid or duplicate task ID %q", task.ID)
		}
		seen[task.ID] = true
	}
	report := AgentComparisonReport{SingleRuns: []AgentRunRecord{}, MultiRuns: []AgentRunRecord{}}
	var err error
	report.SingleRuns, err = runAgentMode(ctx, tasks, single)
	if err != nil {
		return report, err
	}
	report.MultiRuns, err = runAgentMode(ctx, tasks, multi)
	if err != nil {
		return report, err
	}
	report.Single = summarizeAgentRuns(report.SingleRuns)
	report.Multi = summarizeAgentRuns(report.MultiRuns)
	return report, nil
}

func runAgentMode(ctx context.Context, tasks []AgentTask, run AgentRunFunc) ([]AgentRunRecord, error) {
	records := make([]AgentRunRecord, 0, len(tasks))
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return records, err
		}
		started := time.Now()
		outcome, err := run(ctx, task)
		record := AgentRunRecord{
			TaskID: task.ID, Answer: outcome.Answer, Duration: time.Since(started),
			Usage: outcome.Usage, ToolCalls: outcome.ToolCalls, ToolFailures: outcome.ToolFailures,
			HumanCorrections: outcome.HumanCorrections,
		}
		if err != nil {
			record.Error = err.Error()
		}
		record.Completed = err == nil && outcome.Completed && matchesExpected(outcome.Answer, task.ExpectedKeywords)
		records = append(records, record)
	}
	return records, nil
}

func matchesExpected(answer string, keywords []string) bool {
	normalized := strings.ToLower(answer)
	for _, keyword := range keywords {
		if !strings.Contains(normalized, strings.ToLower(keyword)) {
			return false
		}
	}
	return true
}

func summarizeAgentRuns(records []AgentRunRecord) AgentMetrics {
	metrics := AgentMetrics{Total: len(records)}
	latencies := make([]time.Duration, 0, len(records))
	corrected := 0
	for _, record := range records {
		if record.Completed {
			metrics.Completed++
		}
		if record.HumanCorrections > 0 {
			corrected++
		}
		metrics.TokenUsage.PromptTokens += record.Usage.PromptTokens
		metrics.TokenUsage.CompletionTokens += record.Usage.CompletionTokens
		metrics.TokenUsage.TotalTokens += record.Usage.TotalTokens
		metrics.ToolCalls += record.ToolCalls
		metrics.ToolFailures += record.ToolFailures
		latencies = append(latencies, record.Duration)
	}
	if metrics.Total > 0 {
		metrics.CompletionRate = float64(metrics.Completed) / float64(metrics.Total)
		metrics.HumanCorrectionRate = float64(corrected) / float64(metrics.Total)
	}
	if metrics.ToolCalls > 0 {
		metrics.ToolFailureRate = float64(metrics.ToolFailures) / float64(metrics.ToolCalls)
	}
	metrics.P95Latency = percentile95(latencies)
	return metrics
}

func percentile95(latencies []time.Duration) time.Duration {
	if len(latencies) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := max(0, (95*len(sorted)+99)/100-1)
	return sorted[index]
}
