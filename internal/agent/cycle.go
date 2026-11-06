package agent

import (
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/tools"
)

type cycleDetector struct {
	registry *tools.Registry
	seen     map[string]bool
}

func newCycleDetector(registry *tools.Registry) *cycleDetector {
	return &cycleDetector{registry: registry, seen: make(map[string]bool)}
}

func (d *cycleDetector) Repeated(calls []llm.ToolCall) bool {
	for _, call := range calls {
		key := d.registry.Key(call.Function.Name, call.Function.Arguments)
		if d.seen[key] {
			return true
		}
		d.seen[key] = true
	}
	return false
}
