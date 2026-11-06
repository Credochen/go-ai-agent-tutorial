package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type ToolAdapter struct {
	session  *sdk.ClientSession
	spec     *sdk.Tool
	readOnly bool
}

func NewToolAdapter(session *sdk.ClientSession, spec *sdk.Tool, trustedReadOnly bool) *ToolAdapter {
	return &ToolAdapter{session: session, spec: spec, readOnly: trustedReadOnly}
}

func (t *ToolAdapter) Name() string        { return t.spec.Name }
func (t *ToolAdapter) Description() string { return t.spec.Description }
func (t *ToolAdapter) ReadOnly() bool      { return t.readOnly }
func (t *ToolAdapter) Schema() json.RawMessage {
	schema, _ := json.Marshal(t.spec.InputSchema)
	return schema
}

func (t *ToolAdapter) Execute(ctx context.Context, raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var arguments map[string]any
	if err := decoder.Decode(&arguments); err != nil {
		return nil, err
	}
	result, err := t.session.CallTool(ctx, &sdk.CallToolParams{Name: t.spec.Name, Arguments: arguments})
	if err != nil {
		return nil, err
	}
	if result.IsError {
		return nil, fmt.Errorf("mcp tool error: %s", contentText(result.Content))
	}
	return result.StructuredContent, nil
}

func contentText(contents []sdk.Content) string {
	var text strings.Builder
	for _, content := range contents {
		if value, ok := content.(*sdk.TextContent); ok {
			text.WriteString(value.Text)
		}
	}
	return text.String()
}
