package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	mcpclient "go-ai-agent/internal/mcp"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/security"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mcp client:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	provider, err := observability.Setup("s04-mcp-client", nil)
	if err != nil {
		return err
	}
	defer func() { _ = provider.Shutdown(context.Background()) }()
	transportName := flag.String("transport", "stdio", "stdio 或 http")
	endpoint := flag.String("endpoint", "http://127.0.0.1:8081", "HTTP MCP endpoint")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx, root := observability.Start(ctx, "mcp.client")
	defer func() { observability.Finish(root, err) }()
	var transport sdk.Transport
	if *transportName == "stdio" {
		command := exec.CommandContext(ctx, "go", "run", "./cmd/s04-mcp-server", "-transport", "stdio")
		command.Stderr = os.Stderr
		transport = &sdk.CommandTransport{Command: command}
	} else {
		httpClient, err := security.NewOutboundClientWithHeaders(*endpoint, http.Header{
			"X-Subject":   []string{"local-http"},
			"X-Tenant-ID": []string{"tenant-a"},
		}, nil)
		if err != nil {
			return err
		}
		transport = &sdk.StreamableClientTransport{
			Endpoint: *endpoint, DisableStandaloneSSE: true, HTTPClient: httpClient,
		}
	}
	host, err := mcpclient.Connect(ctx, transport)
	if err != nil {
		return err
	}
	defer host.Close()
	capabilities, err := host.Discover(ctx)
	if err != nil {
		return err
	}
	fmt.Println("Tools:", capabilities.Tools)
	fmt.Println("Resources:", capabilities.Resources)
	fmt.Println("Prompts:", capabilities.Prompts)
	result, err := host.CallTool(ctx, &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"}})
	if err != nil {
		return err
	}
	body, _ := json.Marshal(result.StructuredContent)
	fmt.Println("Ticket:", string(body))
	resource, err := host.ReadResource(ctx, &sdk.ReadResourceParams{URI: "ticket://runbook"})
	if err != nil {
		return err
	}
	fmt.Println("Resource:", resource.Contents[0].Text)
	prompt, err := host.GetPrompt(ctx, &sdk.GetPromptParams{Name: "diagnose_ticket", Arguments: map[string]string{"ticket_id": "TCK-1001"}})
	if err != nil {
		return err
	}
	fmt.Println("Prompt:", prompt.Messages[0].Content.(*sdk.TextContent).Text)
	return nil
}
