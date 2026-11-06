package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/config"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/tools"
)

func main() {
	if err := run(os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "ops-agent:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	scenario := "cpu"
	if len(args) > 1 {
		scenario = args[1]
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	registry := tools.NewRegistry(5*time.Second, 64<<10, nil)
	for _, tool := range simulators.OpsTools() {
		if err := registry.Register(tool, simulators.PermissionOpsRead); err != nil {
			return err
		}
	}

	var model llm.ChatModel
	if cfg.Provider == config.ProviderMock {
		model = simulators.OpsDemoModel(scenario)
	} else {
		model, err = openai.NewClient(openai.Config{
			BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model,
			Timeout: cfg.Timeout, MaxRetries: cfg.MaxRetries,
		})
		if err != nil {
			return err
		}
	}

	ctx := identity.NewContext(context.Background(), identity.Identity{
		Subject: "local-demo", TenantID: "demo-tenant",
		Permissions: map[string]bool{simulators.PermissionOpsRead: true},
	})
	loop := agent.NewLoop(model, registry, cfg.Model, agent.Budget{MaxSteps: 6, MaxTokens: 6000, MaxDuration: 30 * time.Second})
	result, err := loop.Run(ctx, []llm.Message{
		{Role: llm.RoleSystem, Content: "你是只读运维诊断 Agent。必须依据工具证据回答，不得声称已执行变更。"},
		{Role: llm.RoleUser, Content: "诊断预置场景：" + scenario},
	})
	if err != nil {
		return err
	}
	fmt.Println("状态:", result.Status)
	fmt.Println("回答:", result.Answer)
	fmt.Println("模型步数:", len(result.Steps), "Token:", result.Usage.TotalTokens)
	if result.Status != agent.StatusCompleted {
		return fmt.Errorf("agent stopped: %s", result.StopReason)
	}
	return nil
}
