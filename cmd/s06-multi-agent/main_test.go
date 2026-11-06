package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-ai-agent/internal/eval"
)

func TestRunDemoShowsStructuredCollaboration(t *testing.T) {
	setMockEnvironment(t)
	var output bytes.Buffer
	if err := run([]string{}, &output); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"status": "completed"`, `"handoffs"`, `"agent": "requirements"`, `"agent": "reviewer"`} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("demo output missing %q:\n%s", expected, output.String())
		}
	}
}

func TestRunEvalComparesThirtyTasks(t *testing.T) {
	setMockEnvironment(t)
	var output bytes.Buffer
	if err := run([]string{"-eval", "-tasks", "../../stages/06-multi-agent/testdata/tasks.json"}, &output); err != nil {
		t.Fatal(err)
	}
	var report eval.AgentComparisonReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("invalid report JSON: %v\n%s", err, output.String())
	}
	if report.Single.Total != 30 || report.Multi.Total != 30 {
		t.Fatalf("unexpected task totals: %+v %+v", report.Single, report.Multi)
	}
	if report.Single.Completed != 20 || report.Multi.Completed != 30 {
		t.Fatalf("unexpected A/B completion: single=%d multi=%d", report.Single.Completed, report.Multi.Completed)
	}
	if report.Multi.HumanCorrectionRate != 1.0/6.0 {
		t.Fatalf("unexpected human correction rate: %f", report.Multi.HumanCorrectionRate)
	}
	if report.Multi.ToolCalls != 10 || report.Multi.ToolFailures != 1 {
		t.Fatalf("unexpected simulated tool metrics: %+v", report.Multi)
	}
	if report.Single.TokenUsage.TotalTokens == 0 || report.Multi.TokenUsage.TotalTokens == 0 {
		t.Fatal("token cost must be reported for both modes")
	}
}

func TestLoadAgentTasksRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	content := []byte("[]" + strings.Repeat(" ", 4<<20) + "garbage")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAgentTasks(path); err == nil {
		t.Fatal("expected oversized task file to be rejected")
	}
}

func TestRepositoryToolRejectsEmptyQuery(t *testing.T) {
	if _, err := (repositoryTool{}).Execute(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected empty repository query to be rejected")
	}
}

func setMockEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"LLM_PROVIDER", "LLM_BASE_URL", "LLM_API_KEY", "LLM_MODEL", "LLM_EMBEDDING_MODEL",
		"LLM_TIMEOUT", "LLM_MAX_RETRIES",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("LLM_PROVIDER", "mock")
}
