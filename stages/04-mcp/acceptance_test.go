package mcp_acceptance_test

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go-ai-agent/internal/identity"
	mcpclient "go-ai-agent/internal/mcp"
)

func TestStageFourCapabilities(t *testing.T) {
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	actor := identity.Identity{Subject: "acceptance", TenantID: "tenant-a", Permissions: map[string]bool{"ticket:read": true}}
	server := mcpclient.NewTicketServer(actor)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = server.Run(ctx, serverTransport) }()
	host, err := mcpclient.Connect(context.Background(), clientTransport)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	capabilities, err := host.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(capabilities.Tools) != 3 || len(capabilities.Resources) != 1 || len(capabilities.Prompts) != 1 {
		t.Fatalf("capabilities = %+v", capabilities)
	}
}
