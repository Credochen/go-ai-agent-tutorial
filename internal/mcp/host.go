package mcp

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Host struct {
	session *sdk.ClientSession
}

func Connect(ctx context.Context, transport sdk.Transport) (*Host, error) {
	client := sdk.NewClient(&sdk.Implementation{Name: "ticketing-mcp-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	return &Host{session: session}, nil
}

func (h *Host) Close() error { return h.session.Close() }

func (h *Host) Session() *sdk.ClientSession { return h.session }

type Capabilities struct {
	Tools     []string
	Resources []string
	Prompts   []string
}

func (h *Host) Discover(ctx context.Context) (Capabilities, error) {
	var result Capabilities
	tools, err := h.session.ListTools(ctx, nil)
	if err != nil {
		return result, err
	}
	for _, tool := range tools.Tools {
		result.Tools = append(result.Tools, tool.Name)
	}
	resources, err := h.session.ListResources(ctx, nil)
	if err != nil {
		return result, err
	}
	for _, resource := range resources.Resources {
		result.Resources = append(result.Resources, resource.URI)
	}
	prompts, err := h.session.ListPrompts(ctx, nil)
	if err != nil {
		return result, err
	}
	for _, prompt := range prompts.Prompts {
		result.Prompts = append(result.Prompts, prompt.Name)
	}
	return result, nil
}
