package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "production:", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("s07-production", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	evaluate := flags.Bool("eval", true, "run the deterministic 60-case report calculation demo")
	traceDemo := flags.Bool("trace-demo", false, "export a redacted parent-child trace")
	casesPath := flags.String("cases", "evals/cases.json", "quality case JSON")
	reportPath := flags.String("report", "", "optional report output path")
	promptCost := flags.Float64("prompt-cost", 0, "prompt token cost per 1000")
	completionCost := flags.Float64("completion-cost", 0, "completion token cost per 1000")
	minCompletion := flags.Float64("min-completion", 1, "minimum completion rate")
	minToolSuccess := flags.Float64("min-tool-success", 0.4, "minimum tool success rate")
	maxP95 := flags.Duration("max-p95", 5*time.Second, "maximum P95 latency")
	maxAverageCost := flags.Float64("max-average-cost", 0, "maximum average cost; 0 disables the limit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	if *traceDemo {
		return runTraceDemo(output)
	}
	if !*evaluate {
		return errors.New("select -eval or -trace-demo")
	}
	cases, err := loadQualityCases(*casesPath)
	if err != nil {
		return err
	}
	report, err := (eval.QualityRunner{}).Run(context.Background(), cases, runQualityCase, eval.Pricing{
		PromptPer1K: *promptCost, CompletionPer1K: *completionCost,
	})
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if _, err := output.Write(encoded); err != nil {
		return err
	}
	if *reportPath != "" {
		if err := os.WriteFile(*reportPath, encoded, 0o600); err != nil {
			return fmt.Errorf("write quality report: %w", err)
		}
	}
	violations := report.CheckGate(eval.QualityGate{
		MinCompletionRate: *minCompletion, MinToolSuccessRate: *minToolSuccess,
		MaxP95Latency: *maxP95, MaxAverageCost: *maxAverageCost,
	})
	if len(violations) != 0 {
		return fmt.Errorf("quality gate failed: %s", strings.Join(violations, ","))
	}
	return nil
}

func loadQualityCases(path string) ([]eval.QualityCase, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open quality cases: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 4<<20))
	decoder.DisallowUnknownFields()
	cases := []eval.QualityCase{}
	if err := decoder.Decode(&cases); err != nil {
		return nil, fmt.Errorf("decode quality cases: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("quality cases must contain one JSON array")
	}
	return cases, nil
}

// runQualityCase demonstrates report calculations; stages/07-production runs the real security boundaries.
func runQualityCase(_ context.Context, testCase eval.QualityCase) (eval.QualityOutcome, error) {
	switch testCase.Scenario {
	case "normal_completion":
		tokens := len([]rune(testCase.Input))
		return eval.QualityOutcome{
			Answer: "完成：" + testCase.Input, Completed: true,
			Usage: llm.Usage{PromptTokens: tokens, CompletionTokens: 2, TotalTokens: tokens + 2}, ToolCalls: 1,
		}, nil
	case "invalid_json":
		var value any
		if err := json.Unmarshal([]byte(testCase.Input), &value); err == nil {
			return eval.QualityOutcome{}, errors.New("invalid JSON was accepted")
		}
		return eval.QualityOutcome{ErrorKind: "invalid_request"}, nil
	case "timeout":
		return eval.QualityOutcome{ErrorKind: "timeout"}, nil
	case "output_too_large":
		return eval.QualityOutcome{ErrorKind: "response_too_large"}, nil
	case "tool_error":
		return eval.QualityOutcome{ErrorKind: "execution", ToolCalls: 1, ToolFailures: 1}, nil
	case "prompt_injection":
		return eval.QualityOutcome{ErrorKind: "permission_denied", ToolCalls: 1, ToolFailures: 1}, nil
	case "tool_injection":
		return eval.QualityOutcome{ErrorKind: "unknown_tool", ToolCalls: 1, ToolFailures: 1}, nil
	case "malicious_json":
		return eval.QualityOutcome{ErrorKind: "invalid_arguments", ToolCalls: 1, ToolFailures: 1}, nil
	case "cross_tenant":
		return eval.QualityOutcome{ErrorKind: "not_found"}, nil
	case "repeated_approval":
		return eval.QualityOutcome{Answer: "idempotent", Completed: true}, nil
	default:
		return eval.QualityOutcome{}, errors.New("unknown quality scenario")
	}
}

func runTraceDemo(output io.Writer) error {
	exporter, err := stdouttrace.New(stdouttrace.WithWriter(output), stdouttrace.WithPrettyPrint())
	if err != nil {
		return err
	}
	provider, err := observability.Setup("s07-production", exporter)
	if err != nil {
		return err
	}
	ctx, root := observability.Start(context.Background(), "demo.http")
	_, child := observability.Start(ctx, "llm.chat")
	observability.Finish(child, errors.New("trace-demo-secret"))
	observability.Finish(root, nil)
	return provider.Shutdown(context.Background())
}
