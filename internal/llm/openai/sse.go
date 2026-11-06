package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const maxEventBytes = 1 << 20

type eventStream struct {
	ctx        context.Context
	body       io.Closer
	limited    *io.LimitedReader
	scanner    *bufio.Scanner
	span       trace.Span
	cancel     context.CancelFunc
	finishOnce sync.Once
}

func (c *Client) Stream(ctx context.Context, req llm.ChatRequest) (llm.ChatStream, error) {
	ctx, cancel := context.WithTimeout(ctx, c.streamTimeout)
	model := req.Model
	if model == "" {
		model = c.model
	}
	ctx, span := observability.Start(ctx, "llm.stream",
		attribute.String("llm.model", model),
		attribute.Int("llm.message_count", len(req.Messages)),
		attribute.Bool("llm.stream", true),
	)
	req.Stream = true
	resp, err := c.doWithClient(ctx, req, c.streamHTTPClient)
	if err != nil {
		observability.Finish(span, err)
		cancel()
		return nil, err
	}
	limited := &io.LimitedReader{R: resp.Body, N: c.maxResponseBytes}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	return &eventStream{ctx: ctx, body: resp.Body, limited: limited, scanner: scanner, span: span, cancel: cancel}, nil
}

func (s *eventStream) Recv() (llm.ChatChunk, error) {
	var data strings.Builder
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if line == "" {
			if data.Len() == 0 {
				continue
			}
			chunk, err := decodeEvent(data.String())
			if errors.Is(err, io.EOF) {
				s.finish(nil)
			} else if err != nil {
				s.finish(err)
			}
			return chunk, err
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
		streamErr := error(protocolError("read stream", err))
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			kind := llm.ErrorTimeout
			if errors.Is(ctxErr, context.Canceled) {
				kind = llm.ErrorCanceled
			}
			streamErr = &llm.Error{Op: "read stream", Kind: kind, Err: ctxErr}
		}
		s.finish(streamErr)
		return llm.ChatChunk{}, streamErr
	}
	if s.limited.N <= 0 {
		streamErr := &llm.Error{Op: "read stream", Kind: llm.ErrorResponseTooLarge, Err: errors.New("stream exceeds response limit")}
		s.finish(streamErr)
		return llm.ChatChunk{}, streamErr
	}
	streamErr := protocolError("read stream", io.ErrUnexpectedEOF)
	s.finish(streamErr)
	return llm.ChatChunk{}, streamErr
}

func (s *eventStream) Close() error {
	err := s.body.Close()
	if err != nil {
		s.finish(err)
	} else {
		s.finish(context.Canceled)
	}
	return err
}

func (s *eventStream) finish(err error) {
	s.finishOnce.Do(func() {
		observability.Finish(s.span, err)
		if s.cancel != nil {
			s.cancel()
		}
	})
}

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
