package gateway_acceptance_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-ai-agent/internal/gateway"
	"go-ai-agent/internal/llm/mock"
)

func TestStageOneOfflineAcceptance(t *testing.T) {
	handler := gateway.NewHandler(mock.DefaultChatModel(), nil, nil, 4096)
	server := httptest.NewServer(handler)
	defer server.Close()

	resp, err := http.Post(server.URL+"/chat", "application/json", strings.NewReader(`{"message":"你好"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d", resp.StatusCode)
	}

	streamResp, err := http.Post(server.URL+"/chat/stream", "application/json", strings.NewReader(`{"message":"你好"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer streamResp.Body.Close()
	if streamResp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type = %s", streamResp.Header.Get("Content-Type"))
	}
}
