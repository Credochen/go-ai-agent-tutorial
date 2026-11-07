package tools_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/tools"
)

type catalogTool struct {
	name   string
	schema json.RawMessage
}

func (t catalogTool) Name() string            { return t.name }
func (t catalogTool) Description() string     { return "fake" }
func (t catalogTool) ReadOnly() bool          { return true }
func (t catalogTool) Schema() json.RawMessage { return t.schema }
func (t catalogTool) Execute(context.Context, json.RawMessage) (any, error) {
	return map[string]bool{"ok": true}, nil
}

func TestCatalogFiltersSortsAndCopiesMetadata(t *testing.T) {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	sharedSchema := json.RawMessage(`{"type":"object"}`)
	for _, tool := range []catalogTool{{name: "z_tool", schema: sharedSchema}, {name: "a_tool", schema: sharedSchema}} {
		if err := registry.Register(tool, "ops:read"); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.Register(successfulTool("hidden_tool"), "admin:write"); err != nil {
		t.Fatal(err)
	}
	actor := identity.Identity{Subject: "alice", TenantID: "tenant-a", Permissions: map[string]bool{"ops:read": true}}
	catalog := registry.Catalog(actor)
	if len(catalog) != 2 || catalog[0].Name != "a_tool" || catalog[1].Name != "z_tool" {
		t.Fatalf("catalog = %+v", catalog)
	}
	entry := catalog[0]
	if entry.Description != "fake" || !entry.ReadOnly || entry.RequiredPermission != "ops:read" || len(entry.Schema) == 0 {
		t.Fatalf("catalog entry = %+v", entry)
	}
	catalog[0].Schema[0] = 'X'
	if registry.Catalog(actor)[0].Schema[0] != '{' || sharedSchema[0] != '{' {
		t.Fatal("catalog schema aliases registered tool metadata")
	}
}
