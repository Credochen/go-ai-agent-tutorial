package mock

import (
	"context"
	"io"

	"go-ai-agent/internal/llm"
)

func (m *ChatModel) Stream(ctx context.Context, req llm.ChatRequest) (llm.ChatStream, error) {
	resp, err := m.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	content := []rune(resp.Message.Content)
	middle := len(content) / 2
	chunks := []llm.ChatChunk{
		{ID: resp.ID, Model: resp.Model, Delta: llm.Message{Role: llm.RoleAssistant, Content: string(content[:middle])}},
		{ID: resp.ID, Model: resp.Model, Delta: llm.Message{Content: string(content[middle:])}, FinishReason: resp.FinishReason},
		{ID: resp.ID, Model: resp.Model, Usage: &resp.Usage},
	}
	return &sliceStream{chunks: chunks}, nil
}

type sliceStream struct {
	chunks []llm.ChatChunk
	index  int
}

func (s *sliceStream) Recv() (llm.ChatChunk, error) {
	if s.index >= len(s.chunks) {
		return llm.ChatChunk{}, io.EOF
	}
	chunk := s.chunks[s.index]
	s.index++
	return chunk, nil
}

func (s *sliceStream) Close() error { return nil }
