package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"go-ai-agent/internal/llm"
)

const maxEventBytes = 1 << 20

type eventStream struct {
	body    io.Closer
	limited *io.LimitedReader
	scanner *bufio.Scanner
}

func (c *Client) Stream(ctx context.Context, req llm.ChatRequest) (llm.ChatStream, error) {
	req.Stream = true
	resp, err := c.do(ctx, req)
	if err != nil {
		return nil, err
	}
	limited := &io.LimitedReader{R: resp.Body, N: c.maxResponseBytes}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	return &eventStream{body: resp.Body, limited: limited, scanner: scanner}, nil
}

func (s *eventStream) Recv() (llm.ChatChunk, error) {
	var data strings.Builder
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if line == "" {
			if data.Len() == 0 {
				continue
			}
			return decodeEvent(data.String())
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte(10)
		}
	}
	if err := s.scanner.Err(); err != nil {
		return llm.ChatChunk{}, protocolError("read stream", err)
	}
	if s.limited.N <= 0 {
		return llm.ChatChunk{}, &llm.Error{Op: "read stream", Kind: llm.ErrorResponseTooLarge, Err: errors.New("stream exceeds response limit")}
	}
	return llm.ChatChunk{}, protocolError("read stream", io.ErrUnexpectedEOF)
}

func (s *eventStream) Close() error { return s.body.Close() }

func decodeEvent(data string) (llm.ChatChunk, error) {
	data = strings.TrimSpace(data)
	if data == "[DONE]" {
		return llm.ChatChunk{}, io.EOF
	}
	var wire struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Delta        llm.Message `json:"delta"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Usage *llm.Usage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		return llm.ChatChunk{}, protocolError("decode stream event", err)
	}
	chunk := llm.ChatChunk{ID: wire.ID, Model: wire.Model, Usage: wire.Usage}
	if len(wire.Choices) > 0 {
		chunk.Delta = wire.Choices[0].Delta
		chunk.FinishReason = wire.Choices[0].FinishReason
	}
	return chunk, nil
}
