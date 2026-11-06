package openai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-ai-agent/internal/llm"
)

func TestEmbed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected embeddings request: %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"model":"embed-model","data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`)
	}))
	defer server.Close()
	response, err := newClient(server, 0).Embed(context.Background(), llm.EmbedRequest{Input: []string{"one", "two"}})
	if err != nil {
		t.Fatal(err)
	}
	if response.Model != "embed-model" || len(response.Embeddings) != 2 || response.Embeddings[0][0] != 1 || response.Embeddings[1][1] != 1 {
		t.Fatalf("response = %+v", response)
	}
}
