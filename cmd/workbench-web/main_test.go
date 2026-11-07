package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeDist(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<html>工作台</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWebServesStaticAssetsAndSPAFallback(t *testing.T) {
	dist := writeDist(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer upstream.Close()
	handler, err := newHandler(dist, upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	response, body := get(t, server.URL+"/healthz")
	if response.StatusCode != http.StatusOK || string(body) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %s", response.StatusCode, body)
	}
	response, body = get(t, server.URL+"/")
	if response.StatusCode != http.StatusOK || string(body) != "<html>工作台</html>" {
		t.Fatalf("index = %d %s", response.StatusCode, body)
	}
	if cache := response.Header.Get("Cache-Control"); cache != "no-cache" {
		t.Fatalf("index cache-control = %q", cache)
	}
	response, body = get(t, server.URL+"/assets/app.js")
	if response.StatusCode != http.StatusOK || string(body) != "console.log(1)" {
		t.Fatalf("asset = %d %s", response.StatusCode, body)
	}
	response, _ = get(t, server.URL+"/tasks/123")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SPA fallback = %d", response.StatusCode)
	}
}

func TestWebProxiesAPIAndSetsSecurityHeaders(t *testing.T) {
	dist := writeDist(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "demo-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"run-1"}`))
	}))
	defer upstream.Close()
	handler, err := newHandler(dist, upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	request, err := http.NewRequest(http.MethodGet, server.URL+"/api/runs/run-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-API-Key", "demo-key")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("proxied /api = %d", response.StatusCode)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("security headers missing on proxied response")
	}
	request.Header.Set("X-API-Key", "wrong")
	response2, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response2.Body.Close()
	if response2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("proxied auth = %d", response2.StatusCode)
	}
}

func TestWebRejectsInvalidUpstream(t *testing.T) {
	if _, err := newHandler(writeDist(t), "::::not-a-url"); err == nil {
		t.Fatal("invalid upstream accepted")
	}
}

func get(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, body
}
