package session

import (
	"unicode"

	"go-ai-agent/internal/llm"
)

func EstimateTokens(message llm.Message) int {
	ascii := 0
	nonASCII := 0
	for _, r := range message.Content {
		if r <= unicode.MaxASCII {
			ascii++
		} else {
			nonASCII++
		}
	}
	return 2 + nonASCII + (ascii+3)/4
}

func Trim(messages []llm.Message, maxTokens int) []llm.Message {
	if maxTokens <= 0 || len(messages) == 0 {
		return nil
	}
	selected := make([]bool, len(messages))
	used := 0
	for i, message := range messages {
		if message.Role == llm.RoleSystem {
			selected[i] = true
			used += EstimateTokens(message)
		}
	}

	last := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != llm.RoleSystem {
			last = i
			break
		}
	}
	if last >= 0 {
		selected[last] = true
		used += EstimateTokens(messages[last])
	}

	for i := last - 1; i >= 0; i-- {
		if messages[i].Role == llm.RoleSystem {
			continue
		}
		tokens := EstimateTokens(messages[i])
		if used+tokens > maxTokens {
			continue
		}
		selected[i] = true
		used += tokens
	}

	trimmed := make([]llm.Message, 0, len(messages))
	for i, message := range messages {
		if selected[i] {
			trimmed = append(trimmed, message)
		}
	}
	return trimmed
}
