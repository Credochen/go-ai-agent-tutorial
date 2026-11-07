package tools_test

import (
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/tools"
)

func TestCatalogFiltersSortsAndCopiesMetadata(t *testing.T) {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	if err := registry.Register(successfulTool("b_tool"), "ops:read"); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(successfulTool("a_tool"), "admin:write"); err != nil {
		t.Fatal(err)
	}
	actor := identity.Identity{Subject: "alice", TenantID: "tenant-a", Permissions: map[string]bool{"ops:read": true}}
	catalog := registry.Catalog(actor)
	if len(catalog) != 1 {
		t.Fatalf("catalog = %+v", catalog)
	}
	entry := catalog[0]
	if entry.Name != "b_tool" || entry.Description != "fake" || !entry.ReadOnly || entry.RequiredPermission != "ops:read" || len(entry.Schema) == 0 {
		t.Fatalf("catalog entry = %+v", entry)
	}
	catalog[0].Schema[0] = 'X'
	if registry.Catalog(actor)[0].Schema[0] != '{' {
		t.Fatal("catalog schema aliases registered tool metadata")
	}
}
