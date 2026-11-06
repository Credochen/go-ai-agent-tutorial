package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go-ai-agent/internal/identity"
	mcpclient "go-ai-agent/internal/mcp"
	"go-ai-agent/internal/tools"
)

func testActor() identity.Identity {
	return identity.Identity{Subject: "tester", TenantID: "tenant-a", Permissions: map[string]bool{"ticket:read": true}}
}

func connectInMemory(t *testing.T, actor identity.Identity) *mcpclient.Host {
	t.Helper()
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	server := mcpclient.NewTicketServer(actor)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, serverTransport) }()
	host, err := mcpclient.Connect(context.Background(), clientTransport)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = host.Close()
		cancel()
		<-done
	})
	return host
}

func TestDiscoverToolsResourceAndPrompt(t *testing.T) {
	host := connectInMemory(t, testActor())
	ctx := context.Background()
	capabilities, err := host.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(capabilities.Tools) != 3 || len(capabilities.Resources) != 1 || len(capabilities.Prompts) != 1 {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	result, err := host.Session().CallTool(ctx, &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"}})
	if err != nil || result.IsError {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	if !strings.Contains(string(body), "TCK-1001") || !strings.Contains(string(body), "tenant-a") {
		t.Fatalf("ticket = %s", body)
	}
	resource, err := host.Session().ReadResource(ctx, &sdk.ReadResourceParams{URI: "ticket://runbook"})
	if err != nil || !strings.Contains(resource.Contents[0].Text, "不可信输入") {
		t.Fatalf("resource = %+v, error = %v", resource, err)
	}
	prompt, err := host.Session().GetPrompt(ctx, &sdk.GetPromptParams{Name: "diagnose_ticket", Arguments: map[string]string{"ticket_id": "TCK-1001"}})
	if err != nil || len(prompt.Messages) != 1 {
		t.Fatalf("prompt = %+v, error = %v", prompt, err)
	}
}

func TestCrossTenantTicketIsNotFound(t *testing.T) {
	host := connectInMemory(t, testActor())
	result, err := host.Session().CallTool(context.Background(), &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-2001"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || strings.Contains(contentAsText(result.Content), "confidential") {
		t.Fatalf("cross-tenant result = %+v", result)
	}
}

func TestUnauthenticatedActorCannotRead(t *testing.T) {
	host := connectInMemory(t, identity.Identity{})
	result, err := host.Session().CallTool(context.Background(), &sdk.CallToolParams{Name: "search_tickets", Arguments: map[string]any{"query": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("unauthenticated tool call succeeded")
	}
}

func TestToolAdapterUsesInternalRegistry(t *testing.T) {
	host := connectInMemory(t, testActor())
	list, err := host.Session().ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry(time.Second, 4096, nil)
	for _, spec := range list.Tools {
		if spec.Name == "get_ticket" {
			adapter := mcpclient.NewToolAdapter(host.Session(), spec, true)
			if err := registry.Register(adapter, "ticket:read"); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx := identity.NewContext(context.Background(), testActor())
	output, err := registry.Execute(ctx, "get_ticket", json.RawMessage(`{"ticket_id":"TCK-1001"}`))
	if err != nil || !strings.Contains(string(output), "TCK-1001") {
		t.Fatalf("output = %s, error = %v", output, err)
	}
}

func TestCapabilityChangeAndDisconnect(t *testing.T) {
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	server := mcpclient.NewTicketServer(testActor())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, serverTransport) }()
	host, err := mcpclient.Connect(context.Background(), clientTransport)
	if err != nil {
		t.Fatal(err)
	}
	server.AddTool(&sdk.Tool{Name: "ticket_health", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
		})
	list, err := host.Session().ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 4 {
		t.Fatalf("tools after change = %d", len(list.Tools))
	}
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	_, err = host.Session().CallTool(context.Background(), &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"}})
	if err == nil {
		t.Fatal("call after disconnect succeeded")
	}
}

func contentAsText(contents []sdk.Content) string {
	var result string
	for _, content := range contents {
		if text, ok := content.(*sdk.TextContent); ok {
			result += text.Text
		}
	}
	return result
}
