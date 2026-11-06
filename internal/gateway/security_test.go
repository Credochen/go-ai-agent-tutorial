package gateway_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/gateway"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
)

func TestOversizedRequestReturns413(t *testing.T) {
	handler := gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096)
	response := postChat(t, handler, "/chat", `{"message":"`+strings.Repeat("a", (1<<20)+64)+`"}`)
	if response.Code != 413 {
		t.Fatalf("oversized request status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestOversizedTrailingWhitespaceReturns413(t *testing.T) {
	handler := gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096)
	response := postChat(t, handler, "/chat", `{"message":"hi"}`+strings.Repeat(" ", (1<<20)+64))
	if response.Code != 413 {
		t.Fatalf("oversized trailing whitespace status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestMultipleJSONObjectsStillReturn400(t *testing.T) {
	handler := gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096)
	response := postChat(t, handler, "/chat", `{"message":"one"}{"message":"two"}`)
	if response.Code != 400 {
		t.Fatalf("multiple JSON status = %d, want 400", response.Code)
	}
}

func TestRequestTimeoutAppliesToModel(t *testing.T) {
	handler := gateway.NewHandler(blockingGatewayModel{}, nil, testLogger(), 4096).WithRequestTimeout(10 * time.Millisecond)
	response := postChat(t, handler, "/chat", `{"message":"timeout"}`)
	if response.Code != 504 {
		t.Fatalf("timeout status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestStreamHasIndependentDeadlineAfterHeaders(t *testing.T) {
	handler := gateway.NewHandler(streamGatewayModel{}, nil, testLogger(), 4096).
		WithRequestTimeout(5 * time.Millisecond).WithStreamTimeout(50 * time.Millisecond)
	started := time.Now()
	response := postChat(t, handler, "/chat/stream", `{"message":"stream"}`)
	elapsed := time.Since(started)
	if elapsed < 35*time.Millisecond {
		t.Fatalf("stream used the shorter chat deadline: %v", elapsed)
	}
	if !strings.Contains(response.Body.String(), "first chunk") {
		t.Fatalf("stream did not flush the first chunk: %q", response.Body.String())
	}
}

func TestResponseWriteDeadlinesMatchRequestType(t *testing.T) {
	for _, test := range []struct {
		path    string
		timeout time.Duration
	}{
		{path: "/chat", timeout: 40 * time.Millisecond},
		{path: "/chat/stream", timeout: 80 * time.Millisecond},
	} {
		t.Run(test.path, func(t *testing.T) {
			handler := gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096).
				WithRequestTimeout(40 * time.Millisecond).WithStreamTimeout(80 * time.Millisecond)
			writer := &deadlineCaptureWriter{ResponseRecorder: httptest.NewRecorder()}
			started := time.Now()
			handler.ServeHTTP(writer, httptest.NewRequest("POST", test.path, strings.NewReader(`{"message":"hello"}`)))
			remaining := writer.writeDeadline.Sub(started)
			if writer.writeDeadline.IsZero() || remaining < test.timeout/2 || remaining > test.timeout+time.Second {
				t.Fatalf("write deadline = %v, remaining = %v, want approximately %v", writer.writeDeadline, remaining, test.timeout)
			}
		})
	}
}

type deadlineCaptureWriter struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (w *deadlineCaptureWriter) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadline = deadline
	return nil
}

type blockingGatewayModel struct{}

func (blockingGatewayModel) Chat(ctx context.Context, _ llm.ChatRequest) (llm.ChatResponse, error) {
	<-ctx.Done()
	return llm.ChatResponse{}, ctx.Err()
}
func (blockingGatewayModel) Stream(ctx context.Context, _ llm.ChatRequest) (llm.ChatStream, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type streamGatewayModel struct{}

func (streamGatewayModel) Chat(context.Context, llm.ChatRequest) (llm.ChatResponse, error) {
	return llm.ChatResponse{}, nil
}
func (streamGatewayModel) Stream(ctx context.Context, _ llm.ChatRequest) (llm.ChatStream, error) {
	return &blockingGatewayStream{ctx: ctx}, nil
}

type blockingGatewayStream struct {
	ctx   context.Context
	calls int
}

func (s *blockingGatewayStream) Recv() (llm.ChatChunk, error) {
	s.calls++
	if s.calls == 1 {
		return llm.ChatChunk{Delta: llm.Message{Content: "first chunk"}}, nil
	}
	<-s.ctx.Done()
	return llm.ChatChunk{}, s.ctx.Err()
}
func (*blockingGatewayStream) Close() error { return nil }
