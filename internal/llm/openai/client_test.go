package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/openai"
)

func newClient(server *httptest.Server, retries int) *openai.Client {
	client, err := openai.NewClient(openai.Config{
		BaseURL: server.URL + "/v1", APIKey: "test-secret", Model: "test-model",
		MaxRetries: retries, HTTPClient: server.Client(),
	})
	if err != nil {
		panic(err)
	}
	return client
}

func TestChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected path or auth: %s", r.URL.Path)
		}
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Model != "test-model" {
			t.Errorf("model = %q", req.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chat-1","model":"test-model","created":123,"choices":[{"message":{"role":"assistant","content":"你好"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	defer server.Close()

	resp, err := newClient(server, 0).Chat(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Message.Content != "你好" || resp.Usage.TotalTokens != 5 || resp.FinishReason != "stop" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestChatStatusErrors(t *testing.T) {
	tests := []struct {
		status int
		kind   llm.ErrorKind
	}{
		{http.StatusBadRequest, llm.ErrorInvalidRequest},
		{http.StatusUnauthorized, llm.ErrorAuthentication},
		{http.StatusTooManyRequests, llm.ErrorRateLimit},
		{http.StatusServiceUnavailable, llm.ErrorUpstream},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprint(w, `{"error":{"message":"upstream message"}}`)
			}))
			defer server.Close()
			_, err := newClient(server, 0).Chat(context.Background(), llm.ChatRequest{})
			var llmErr *llm.Error
			if !errors.As(err, &llmErr) || llmErr.Kind != tt.kind || llmErr.StatusCode != tt.status {
				t.Fatalf("error = %#v, want kind %s", err, tt.kind)
			}
			if strings.Contains(err.Error(), "test-secret") {
				t.Fatal("error leaked API key")
			}
		})
	}
}

func TestChatRetriesRateLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	resp, err := newClient(server, 2).Chat(context.Background(), llm.ChatRequest{})
	if err != nil || resp.Message.Content != "ok" || calls.Load() != 3 {
		t.Fatalf("response = %+v, calls = %d, error = %v", resp, calls.Load(), err)
	}
}

func TestChatRejectsInvalidJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not-json")
	}))
	defer server.Close()
	_, err := newClient(server, 3).Chat(context.Background(), llm.ChatRequest{})
	var llmErr *llm.Error
	if !errors.As(err, &llmErr) || llmErr.Kind != llm.ErrorProtocol {
		t.Fatalf("error = %v", err)
	}
}

func TestChatRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, strings.Repeat("x", 65))
	}))
	defer server.Close()
	client, _ := openai.NewClient(openai.Config{BaseURL: server.URL, APIKey: "secret", Model: "model", MaxResponseBytes: 64})
	_, err := client.Chat(context.Background(), llm.ChatRequest{})
	var llmErr *llm.Error
	if !errors.As(err, &llmErr) || llmErr.Kind != llm.ErrorResponseTooLarge {
		t.Fatalf("error = %v", err)
	}
}

func TestChatTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
	}))
	defer server.Close()
	httpClient := server.Client()
	httpClient.Timeout = 10 * time.Millisecond
	client, _ := openai.NewClient(openai.Config{BaseURL: server.URL, APIKey: "secret", Model: "model", HTTPClient: httpClient})
	_, err := client.Chat(context.Background(), llm.ChatRequest{})
	var llmErr *llm.Error
	if !errors.As(err, &llmErr) || llmErr.Kind != llm.ErrorTimeout {
		t.Fatalf("error = %v", err)
	}
}

func TestChatHonorsCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newClient(server, 3).Chat(ctx, llm.ChatRequest{})
	var llmErr *llm.Error
	if !errors.As(err, &llmErr) || llmErr.Kind != llm.ErrorCanceled || !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func TestStreamParsesFragmentedSSE(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Stream {
			t.Error("stream flag was not sent")
		}
		flusher := w.(http.Flusher)
		parts := []string{
			`data: {"id":"s1","model":"m","choices":[{"delta":{"role":"assistant","content":"你"}}]}`,
			`data: {"id":"s1","choices":[{"delta":{"content":"好"},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"total_tokens":2}}`,
			`data: [DONE]`,
		}
		for _, part := range parts {
			fmt.Fprintln(w, part)
			fmt.Fprintln(w)
			flusher.Flush()
		}
	}))
	defer server.Close()
	stream, err := newClient(server, 3).Stream(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var content strings.Builder
	var usage *llm.Usage
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content.WriteString(chunk.Delta.Content)
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
	if content.String() != "你好" || usage == nil || usage.TotalTokens != 2 {
		t.Fatalf("content = %q, usage = %+v", content.String(), usage)
	}
}

func TestStreamRejectsInterruptedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"partial"}}]}`)
		fmt.Fprintln(w)
	}))
	defer server.Close()
	stream, err := newClient(server, 3).Stream(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	_, err = stream.Recv()
	var llmErr *llm.Error
	if !errors.As(err, &llmErr) || llmErr.Kind != llm.ErrorProtocol || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("error = %v", err)
	}
}
