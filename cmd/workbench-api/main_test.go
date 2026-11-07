package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOfflineCompositionHealthAndReady(t *testing.T) {
	t.Setenv("MYSQL_DSN", "")
	t.Setenv("QDRANT_URL", "")
	t.Setenv("TEMPORAL_ADDRESS", "")
	handler, cleanup, err := build()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, path := range []string{"/healthz", "/readyz"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, response.Code)
		}
	}
}
