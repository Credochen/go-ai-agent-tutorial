package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go-ai-agent/internal/identity"
	mcpclient "go-ai-agent/internal/mcp"
)

type identityTransport struct {
	base    http.RoundTripper
	subject string
	tenant  string
}

func (t identityTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header.Set("X-Subject", t.subject)
	clone.Header.Set("X-Tenant-ID", t.tenant)
	return t.base.RoundTrip(clone)
}

func TestStreamableHTTP(t *testing.T) {
	handler := sdk.NewStreamableHTTPHandler(func(request *http.Request) *sdk.Server {
		actor := identity.Identity{
			Subject: request.Header.Get("X-Subject"), TenantID: request.Header.Get("X-Tenant-ID"),
			Permissions: map[string]bool{"ticket:read": request.Header.Get("X-Subject") != ""},
		}
		return mcpclient.NewTicketServer(actor)
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	server := httptest.NewServer(handler)
	defer server.Close()
	transport := &sdk.StreamableClientTransport{
		Endpoint: server.URL, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: identityTransport{base: http.DefaultTransport, subject: "http-user", tenant: "tenant-a"}},
	}
	host, err := mcpclient.Connect(context.Background(), transport)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	capabilities, err := host.Discover(context.Background())
	if err != nil || len(capabilities.Tools) != 3 {
		t.Fatalf("capabilities = %+v, error = %v", capabilities, err)
	}
	result, err := host.Session().CallTool(context.Background(), &sdk.CallToolParams{Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"}})
	if err != nil || result.IsError {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
}

func TestHTTPRejectsMissingIdentity(t *testing.T) {
	handler := sdk.NewStreamableHTTPHandler(func(request *http.Request) *sdk.Server {
		return mcpclient.NewTicketServer(identity.Identity{})
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	server := httptest.NewServer(handler)
	defer server.Close()
	host, err := mcpclient.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: server.URL, DisableStandaloneSSE: true})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	result, err := host.Session().CallTool(context.Background(), &sdk.CallToolParams{Name: "search_tickets", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("missing identity was accepted")
	}
}
