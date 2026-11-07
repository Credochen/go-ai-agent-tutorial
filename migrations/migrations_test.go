package migrations_test

import (
	"strings"
	"testing"

	"go-ai-agent/migrations"
)

func TestWorkbenchMigrationContainsRequiredTablesAndRollback(t *testing.T) {
	up, err := migrations.Files.ReadFile("001_workbench.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"agent_runs", "agent_steps", "agent_events", "tool_approvals", "knowledge_documents"} {
		if !strings.Contains(string(up), "CREATE TABLE "+table) {
			t.Fatalf("migration missing %s", table)
		}
	}
	down, err := migrations.Files.ReadFile("001_workbench.down.sql")
	if err != nil || !strings.Contains(string(down), "DROP TABLE agent_runs") {
		t.Fatalf("invalid rollback: %s, %v", down, err)
	}
}
