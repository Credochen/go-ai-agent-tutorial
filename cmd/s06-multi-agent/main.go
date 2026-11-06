package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"go-ai-agent/internal/config"
	"go-ai-agent/internal/eval"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "multi-agent:", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("s06-multi-agent", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	evaluate := flags.Bool("eval", false, "run the 30-task single/multi-agent comparison")
	tasksPath := flags.String("tasks", "stages/06-multi-agent/testdata/tasks.json", "evaluation task JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	runtime := demoRuntime{config: cfg}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if *evaluate {
		tasks, err := loadAgentTasks(*tasksPath)
		if err != nil {
			return err
		}
		report, err := (eval.Runner{}).Compare(context.Background(), tasks, runtime.runSingle, runtime.runMulti)
		if err != nil {
			return err
		}
		return encoder.Encode(report)
	}
	result, err := runtime.collaborate(context.Background(), eval.AgentTask{
		ID: "demo-001", Input: "分析需求、代码影响并补充测试：密码重置令牌",
		ExpectedKeywords: []string{"验收", "测试"},
	})
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}

func loadAgentTasks(path string) ([]eval.AgentTask, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open evaluation tasks: %w", err)
	}
	defer file.Close()
	const maxTaskFileBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxTaskFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read evaluation tasks: %w", err)
	}
	if len(raw) > maxTaskFileBytes {
		return nil, fmt.Errorf("evaluation tasks exceed %d bytes", maxTaskFileBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	tasks := []eval.AgentTask{}
	if err := decoder.Decode(&tasks); err != nil {
		return nil, fmt.Errorf("decode evaluation tasks: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("evaluation tasks must contain one JSON array")
	}
	return tasks, nil
}
