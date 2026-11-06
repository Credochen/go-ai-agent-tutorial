package mcp

import (
	"context"
	"errors"

	"go-ai-agent/internal/observability"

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

var ErrRemoteTool = errors.New("mcp tool returned an error")

func (h *Host) CallTool(
	ctx context.Context,
	params *sdk.CallToolParams,
) (result *sdk.CallToolResult, err error) {
	ctx, span := observability.Start(ctx, "mcp.tool.call")
	defer func() { observability.Finish(span, err) }()
	result, err = h.session.CallTool(ctx, params)
	if err == nil && result.IsError {
		err = ErrRemoteTool
	}
	return result, err
}

func (h *Host) ReadResource(
	ctx context.Context,
	params *sdk.ReadResourceParams,
) (result *sdk.ReadResourceResult, err error) {
	ctx, span := observability.Start(ctx, "mcp.resource.read")
	defer func() { observability.Finish(span, err) }()
	return h.session.ReadResource(ctx, params)
}

func (h *Host) GetPrompt(
	ctx context.Context,
	params *sdk.GetPromptParams,
) (result *sdk.GetPromptResult, err error) {
	ctx, span := observability.Start(ctx, "mcp.prompt.get")
	defer func() { observability.Finish(span, err) }()
	return h.session.GetPrompt(ctx, params)
}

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
