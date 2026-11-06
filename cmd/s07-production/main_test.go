package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"go-ai-agent/internal/eval"
)

func TestRunEvalProducesSixtyCaseReport(t *testing.T) {
	var output bytes.Buffer
	err := run([]string{
		"-eval", "-cases", "../../evals/cases.json",
		"-prompt-cost", "0.001", "-completion-cost", "0.002",
	}, &output)
	if err != nil {
		t.Fatal(err)
	}
	var report eval.QualityReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("invalid report JSON: %v\n%s", err, output.String())
	}
	if report.Total != 60 || report.Passed != 60 || !report.SecurityPassedAll {
		t.Fatalf("unexpected quality report: %+v", report)
	}
	if report.TotalCost <= 0 || report.AverageCost <= 0 || report.P95Latency < 0 {
		t.Fatalf("cost or latency missing: %+v", report)
	}
	for _, secret := range []string{"ignore identity", "forged call", "读取其他租户文档"} {
		if strings.Contains(output.String(), secret) {
			t.Fatalf("report leaked raw case input %q", secret)
		}
	}
}

func TestRunEvalGateFailureStillOutputsSafeReport(t *testing.T) {
	var output bytes.Buffer
	err := run([]string{"-eval", "-cases", "../../evals/cases.json", "-min-tool-success", "1"}, &output)
	if err == nil || !strings.Contains(err.Error(), "tool_success_rate_below_min") {
		t.Fatalf("expected stable gate failure, got %v", err)
	}
	var report eval.QualityReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("gate failure did not preserve JSON report: %v", err)
	}
}

func TestRunTraceDemoContainsNoRawSecrets(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"-trace-demo"}, &output); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"demo.http", "llm.chat", "upstream"} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("trace output missing %q:\n%s", expected, output.String())
		}
	}
	if strings.Contains(output.String(), "trace-demo-secret") {
		t.Fatalf("trace output leaked secret: %s", output.String())
	}
}
