package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go-ai-agent/internal/identity"
	mcpserver "go-ai-agent/internal/mcp"
)

func main() {
	log.SetOutput(os.Stderr)
	transport := flag.String("transport", "stdio", "stdio 或 http")
	addr := flag.String("addr", ":8081", "HTTP 监听地址")
	flag.Parse()
	switch *transport {
	case "stdio":
		actor := identity.Identity{Subject: "local-stdio", TenantID: "tenant-a", Permissions: map[string]bool{"ticket:read": true}}
		if err := mcpserver.NewTicketServer(actor).Run(context.Background(), &sdk.StdioTransport{}); err != nil {
			log.Fatal(err)
		}
	case "http":
		handler := sdk.NewStreamableHTTPHandler(func(request *http.Request) *sdk.Server {
			actor := identity.Identity{
				Subject: request.Header.Get("X-Subject"), TenantID: request.Header.Get("X-Tenant-ID"),
				Permissions: map[string]bool{"ticket:read": request.Header.Get("X-Subject") != ""},
			}
			return mcpserver.NewTicketServer(actor)
		}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
		log.Printf("MCP Streamable HTTP listening on %s", *addr)
		log.Fatal(http.ListenAndServe(*addr, handler))
	default:
		log.Fatalf("unknown transport %q", *transport)
	}
}
