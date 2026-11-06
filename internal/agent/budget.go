package agent

import (
	"time"

	"go-ai-agent/internal/llm"
)

type Budget struct {
	MaxSteps    int
	MaxTokens   int
	MaxDuration time.Duration
}

func (b Budget) withDefaults() Budget {
	if b.MaxSteps <= 0 {
		b.MaxSteps = 6
	}
	if b.MaxTokens <= 0 {
		b.MaxTokens = 8000
	}
	if b.MaxDuration <= 0 {
		b.MaxDuration = 30 * time.Second
	}
	return b
}

func addUsage(total, current llm.Usage) llm.Usage {
	total.PromptTokens += current.PromptTokens
	total.CompletionTokens += current.CompletionTokens
	total.TotalTokens += current.TotalTokens
	return total
}
