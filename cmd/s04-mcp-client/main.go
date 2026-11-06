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
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mcp client:", err)
		os.Exit(1)
	}
}

func run() error {
	transportName := flag.String("transport", "stdio", "stdio 或 http")
	endpoint := flag.String("endpoint", "http://127.0.0.1:8081", "HTTP MCP endpoint")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var transport sdk.Transport
	if *transportName == "stdio" {
		command := exec.CommandContext(ctx, "go", "run", "./cmd/s04-mcp-server", "-transport", "stdio")
		command.Stderr = os.Stderr
		transport = &sdk.CommandTransport{Command: command}
	} else {
		transport = &sdk.StreamableClientTransport{
			Endpoint: *endpoint, DisableStandaloneSSE: true,
			HTTPClient: &http.Client{Transport: headerTransport{base: http.DefaultTransport}},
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
	result, err := host.Session().CallTool(ctx, &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"}})
	if err != nil {
		return err
	}
	body, _ := json.Marshal(result.StructuredContent)
	fmt.Println("Ticket:", string(body))
	resource, err := host.Session().ReadResource(ctx, &sdk.ReadResourceParams{URI: "ticket://runbook"})
	if err != nil {
		return err
	}
	fmt.Println("Resource:", resource.Contents[0].Text)
	prompt, err := host.Session().GetPrompt(ctx, &sdk.GetPromptParams{Name: "diagnose_ticket", Arguments: map[string]string{"ticket_id": "TCK-1001"}})
	if err != nil {
		return err
	}
	fmt.Println("Prompt:", prompt.Messages[0].Content.(*sdk.TextContent).Text)
	return nil
}

type headerTransport struct{ base http.RoundTripper }

func (t headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header.Set("X-Subject", "local-http")
	clone.Header.Set("X-Tenant-ID", "tenant-a")
	return t.base.RoundTrip(clone)
}
