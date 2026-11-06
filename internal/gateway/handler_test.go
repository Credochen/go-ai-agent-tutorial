package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-ai-agent/internal/gateway"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/metrics"
	"go-ai-agent/internal/session"
)

func TestChatMaintainsSessionHistory(t *testing.T) {
	model := mock.DefaultChatModel()
	store := session.NewMemory()
	handler := gateway.NewHandler(model, store, testLogger(), 4096)

	first := postChat(t, handler, "/chat", `{"message":"第一轮"}`)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	var firstBody struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &firstBody)
	if firstBody.SessionID == "" {
		t.Fatal("missing generated session ID")
	}

	second := postChat(t, handler, "/chat", `{"session_id":"`+firstBody.SessionID+`","message":"第二轮"}`)
	if second.Code != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
	requests := model.Requests()
	if len(requests) != 2 || len(requests[1].Messages) != 3 {
		t.Fatalf("requests = %+v", requests)
	}
	if got := len(store.Messages(firstBody.SessionID)); got != 4 {
		t.Fatalf("stored messages = %d, want 4", got)
	}
}

func TestStreamReturnsSSEAndStoresAnswer(t *testing.T) {
	store := session.NewMemory()
	handler := gateway.NewHandler(mock.DefaultChatModel(), store, testLogger(), 4096)
	recorder := postChat(t, handler, "/chat/stream", `{"session_id":"stream-session","message":"你好"}`)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status = %d, headers = %+v", recorder.Code, recorder.Header())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "这是离线") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("unexpected SSE body: %s", body)
	}
	messages := store.Messages("stream-session")
	if len(messages) != 2 || messages[1].Content != "这是离线 Mock 的固定回答。" {
		t.Fatalf("stored messages = %+v", messages)
	}
}

func TestChatValidationAndErrors(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{name: "method", method: http.MethodGet, path: "/chat", status: http.StatusMethodNotAllowed},
		{name: "not found", method: http.MethodPost, path: "/unknown", body: "{}", status: http.StatusNotFound},
		{name: "invalid JSON", method: http.MethodPost, path: "/chat", body: "{", status: http.StatusBadRequest},
		{name: "unknown field", method: http.MethodPost, path: "/chat", body: `{"message":"hi","unknown":true}`, status: http.StatusBadRequest},
		{name: "multiple objects", method: http.MethodPost, path: "/chat", body: `{"message":"hi"}{}`, status: http.StatusBadRequest},
		{name: "empty message", method: http.MethodPost, path: "/chat", body: `{"message":" "}`, status: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tt.status {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, tt.status, recorder.Body.String())
			}
		})
	}
}

func TestChatMapsProviderError(t *testing.T) {
	model := &stubModel{chatErr: &llm.Error{Kind: llm.ErrorRateLimit}}
	handler := gateway.NewHandler(model, nil, testLogger(), 4096)
	recorder := postChat(t, handler, "/chat", `{"message":"hello"}`)
	if recorder.Code != http.StatusTooManyRequests || !strings.Contains(recorder.Body.String(), "rate_limit") {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestStreamReportsMidStreamError(t *testing.T) {
	model := &stubModel{stream: &stubStream{
		chunks: []llm.ChatChunk{{Delta: llm.Message{Content: "partial"}}},
		err:    &llm.Error{Kind: llm.ErrorProtocol},
	}}
	handler := gateway.NewHandler(model, nil, testLogger(), 4096)
	recorder := postChat(t, handler, "/chat/stream", `{"message":"hello"}`)
	body := recorder.Body.String()
	if !strings.Contains(body, "partial") || !strings.Contains(body, "event: error") || !strings.Contains(body, "protocol") {
		t.Fatalf("unexpected body: %s", body)
	}
}

func postChat(t *testing.T, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func testLogger() *metrics.Logger {
	return metrics.NewLogger(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))
}

type stubModel struct {
	chatErr error
	stream  llm.ChatStream
}

func (m *stubModel) Chat(context.Context, llm.ChatRequest) (llm.ChatResponse, error) {
	return llm.ChatResponse{}, m.chatErr
}

func (m *stubModel) Stream(context.Context, llm.ChatRequest) (llm.ChatStream, error) {
	return m.stream, nil
}

type stubStream struct {
	chunks []llm.ChatChunk
	index  int
	err    error
}

func (s *stubStream) Recv() (llm.ChatChunk, error) {
	if s.index < len(s.chunks) {
		chunk := s.chunks[s.index]
		s.index++
		return chunk, nil
	}
	if s.err != nil {
		err := s.err
		s.err = nil
		return llm.ChatChunk{}, err
	}
	return llm.ChatChunk{}, io.EOF
}

func (s *stubStream) Close() error { return nil }
