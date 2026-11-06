package eval

import (
	"context"
	"errors"
	"testing"
	"time"

	"go-ai-agent/internal/llm"
)

func TestRunnerComparesSameTasksAndIsolatesFailures(t *testing.T) {
	tasks := []AgentTask{
		{ID: "task-1", Input: "第一项", ExpectedKeywords: []string{"ok"}},
		{ID: "task-2", Input: "第二项", ExpectedKeywords: []string{"ok"}},
		{ID: "task-3", Input: "第三项", ExpectedKeywords: []string{"ok"}},
	}
	singleCalls := []AgentTask{}
	single := func(_ context.Context, task AgentTask) (AgentOutcome, error) {
		singleCalls = append(singleCalls, task)
		switch task.ID {
		case "task-1":
			return AgentOutcome{
				Answer: "ok", Completed: true,
				Usage:     llm.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
				ToolCalls: 2, ToolFailures: 1,
			}, nil
		case "task-2":
			return AgentOutcome{}, errors.New("model unavailable")
		default:
			return AgentOutcome{Answer: "wrong", Completed: true}, nil
		}
	}
	multi := func(_ context.Context, task AgentTask) (AgentOutcome, error) {
		outcome := AgentOutcome{
			Answer: "ok " + task.ID, Completed: true,
			Usage: llm.Usage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10}, ToolCalls: 1,
		}
		if task.ID == "task-2" {
			outcome.HumanCorrections = 1
		}
		return outcome, nil
	}

	report, err := (Runner{}).Compare(context.Background(), tasks, single, multi)
	if err != nil {
		t.Fatal(err)
	}
	if len(singleCalls) != 3 {
		t.Fatalf("one task failure stopped the batch: %d calls", len(singleCalls))
	}
	if report.Single.Total != 3 || report.Single.Completed != 1 || report.Multi.Completed != 3 {
		t.Fatalf("unexpected completion metrics: %+v %+v", report.Single, report.Multi)
	}
	if report.Single.CompletionRate != 1.0/3.0 || report.Multi.CompletionRate != 1 {
		t.Fatalf("unexpected completion rates: %+v %+v", report.Single, report.Multi)
	}
	if report.Single.TokenUsage.TotalTokens != 5 || report.Multi.TokenUsage.TotalTokens != 30 {
		t.Fatalf("token cost mismatch: %+v %+v", report.Single.TokenUsage, report.Multi.TokenUsage)
	}
	if report.Single.ToolFailureRate != 0.5 || report.Multi.ToolFailureRate != 0 {
		t.Fatalf("tool failure rate mismatch: %+v %+v", report.Single, report.Multi)
	}
	if report.Multi.HumanCorrectionRate != 1.0/3.0 {
		t.Fatalf("human correction rate mismatch: %f", report.Multi.HumanCorrectionRate)
	}
	if len(report.SingleRuns) != 3 || report.SingleRuns[1].Error == "" || report.SingleRuns[2].Completed {
		t.Fatalf("individual run records missing failure details: %+v", report.SingleRuns)
	}
	for i, record := range report.MultiRuns {
		if record.TaskID != tasks[i].ID {
			t.Fatalf("multi-agent did not use the same ordered task set: %+v", report.MultiRuns)
		}
	}
}

func TestPercentile95UsesNearestRank(t *testing.T) {
	latencies := make([]time.Duration, 0, 20)
	for i := 1; i <= 20; i++ {
		latencies = append(latencies, time.Duration(i)*time.Millisecond)
	}
	if got := percentile95(latencies); got != 19*time.Millisecond {
		t.Fatalf("P95 = %v, want 19ms", got)
	}
	if got := percentile95(nil); got != 0 {
		t.Fatalf("empty P95 = %v, want 0", got)
	}
}

func TestRunnerRejectsDuplicateTaskIDs(t *testing.T) {
	tasks := []AgentTask{{ID: "same", Input: "一"}, {ID: "same", Input: "二"}}
	run := func(context.Context, AgentTask) (AgentOutcome, error) {
		return AgentOutcome{Completed: true}, nil
	}
	if _, err := (Runner{}).Compare(context.Background(), tasks, run, run); err == nil {
		t.Fatal("expected duplicate task ID error")
	}
}
