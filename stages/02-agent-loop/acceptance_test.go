package agentloop_acceptance_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/agent"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/tools"
)

func TestFiveOperationsScenarios(t *testing.T) {
	for _, scenario := range simulators.OpsScenarios {
		t.Run(scenario, func(t *testing.T) {
			registry := tools.NewRegistry(time.Second, 4096, nil)
			for _, tool := range simulators.OpsTools() {
				if err := registry.Register(tool, simulators.PermissionOpsRead); err != nil {
					t.Fatal(err)
				}
			}
			loop := agent.NewLoop(simulators.OpsDemoModel(scenario), registry, "mock", agent.Budget{})
			ctx := identity.NewContext(context.Background(), identity.Identity{
				Subject: "acceptance", TenantID: "tenant-a",
				Permissions: map[string]bool{simulators.PermissionOpsRead: true},
			})
			result, err := loop.Run(ctx, []llm.Message{{Role: llm.RoleUser, Content: scenario}})
			if err != nil || result.Status != agent.StatusCompleted || result.Answer == "" {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			if len(result.Steps) != 2 || len(result.Steps[0].ToolResults) != 3 {
				t.Fatalf("unexpected steps: %+v", result.Steps)
			}
			for _, toolResult := range result.Steps[0].ToolResults {
				if strings.Contains(string(toolResult.Output), "error") {
					t.Fatalf("tool failed: %s", toolResult.Output)
				}
			}
		})
	}
}
