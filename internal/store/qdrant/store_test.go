package qdrant_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/store/qdrant"
)

func TestQdrantUpsertScrollAndACL(t *testing.T) {
	var upserted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collections/knowledge/points":
			if r.Method != http.MethodPut || r.URL.Query().Get("wait") != "true" {
				t.Fatalf("upsert request = %s %s", r.Method, r.URL.String())
			}
			var body struct {
				Points []struct {
					ID      uint64          `json:"id"`
					Vector  []float32       `json:"vector"`
					Payload json.RawMessage `json:"payload"`
				} `json:"points"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Points) != 1 || body.Points[0].ID == 0 || len(body.Points[0].Vector) != 2 {
				t.Fatalf("invalid upsert: %+v, %v", body, err)
			}
			upserted.Store(true)
			_, _ = w.Write([]byte(`{"result":{"status":"acknowledged"}}`))
		case "/collections/knowledge/points/scroll":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(mustJSON(t, body["filter"])), "tenant-a") || body["limit"] != float64(10) {
				t.Fatalf("scroll body = %+v", body)
			}
			_, _ = w.Write([]byte(`{"result":{"points":[` +
				`{"id":1,"vector":[0.1,0.2],"payload":{"document_id":"doc-a","version":"v1","section":"runbook","chunk_id":"a:v1:0000","tenant_id":"tenant-a","allowed_subjects":["alice"],"text":"controlled"}},` +
				`{"id":2,"vector":[0.3,0.4],"payload":{"document_id":"doc-b","version":"v1","section":"secret","chunk_id":"b:v1:0000","tenant_id":"tenant-b","text":"tenant-b-secret"}}` +
				`],"next_page_offset":null}}`))
		case "/collections/knowledge/points/delete":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.Contains(string(mustJSON(t, body)), "doc-a") {
				t.Fatalf("delete body = %+v, %v", body, err)
			}
			_, _ = w.Write([]byte(`{"result":{"status":"acknowledged"}}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	chunk := rag.Chunk{DocumentID: "doc-a", Version: "v1", Section: "runbook", ChunkID: "a:v1:0000", TenantID: "tenant-a", AllowedSubjects: []string{"alice"}, Text: "controlled", Embedding: []float32{0.1, 0.2}}
	if err := client.UpsertChunks(context.Background(), []rag.Chunk{chunk}); err != nil {
		t.Fatal(err)
	}
	if !upserted.Load() {
		t.Fatal("upsert was not executed")
	}
	chunks, err := client.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if err != nil || len(chunks) != 1 || chunks[0].ChunkID != chunk.ChunkID || chunks[0].Text != "controlled" || len(chunks[0].Embedding) != 2 {
		t.Fatalf("ListChunks = %+v, %v", chunks, err)
	}
	hidden, err := client.ListChunks(context.Background(), "tenant-a", "bob", 10)
	if err != nil || len(hidden) != 0 {
		t.Fatalf("subject ACL bypass = %+v, %v", hidden, err)
	}
	if err := client.DeleteDocument(context.Background(), "tenant-a", "doc-a", "v1"); err != nil {
		t.Fatal(err)
	}
}

func TestQdrantScrollsPagesAndCapsLimit(t *testing.T) {
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Offset any `json:"offset"`
			Limit  int `json:"limit"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		page := pages.Add(1)
		if body.Limit > 2 {
			t.Fatalf("page limit = %d", body.Limit)
		}
		if page == 1 {
			if body.Offset != nil {
				t.Fatalf("first offset = %+v", body.Offset)
			}
			_, _ = w.Write([]byte(`{"result":{"points":[{"id":1,"vector":[0.1],"payload":{"chunk_id":"a","tenant_id":"tenant-a","text":"a"}}],"next_page_offset":1}}`))
			return
		}
		if body.Offset != float64(1) {
			t.Fatalf("second offset = %+v", body.Offset)
		}
		_, _ = w.Write([]byte(`{"result":{"points":[{"id":2,"vector":[0.2],"payload":{"chunk_id":"b","tenant_id":"tenant-a","text":"b"}}],"next_page_offset":null}}`))
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client(), MaxChunks: 2})
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := client.ListChunks(context.Background(), "tenant-a", "alice", 10000)
	if err != nil || len(chunks) != 2 || pages.Load() != 2 {
		t.Fatalf("paged chunks = %+v pages=%d err=%v", chunks, pages.Load(), err)
	}
}

func TestQdrantRejectsInvalidVectorAndRedactsErrors(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("qdrant-secret-body"))
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	invalid := rag.Chunk{ChunkID: "invalid", TenantID: "tenant-a", Embedding: []float32{float32(math.NaN())}}
	if err := client.UpsertChunks(context.Background(), []rag.Chunk{invalid}); err == nil || calls.Load() != 0 {
		t.Fatalf("invalid vector err=%v calls=%d", err, calls.Load())
	}
	valid := invalid
	valid.Embedding = []float32{0.1}
	err = client.UpsertChunks(context.Background(), []rag.Chunk{valid})
	if err == nil || strings.Contains(err.Error(), "qdrant-secret-body") {
		t.Fatalf("upstream error leaked: %v", err)
	}
}

func TestQdrantPointIDsIncludeTenant(t *testing.T) {
	ids := make(chan uint64, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Points []struct {
				ID uint64 `json:"id"`
			} `json:"points"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		for _, point := range body.Points {
			ids <- point.ID
		}
		_, _ = w.Write([]byte(`{"result":{"status":"acknowledged"}}`))
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []rag.Chunk{
		{ChunkID: "shared:v1:0000", TenantID: "tenant-a", Embedding: []float32{0.1}},
		{ChunkID: "shared:v1:0000", TenantID: "tenant-b", Embedding: []float32{0.1}},
	}
	if err := client.UpsertChunks(context.Background(), chunks); err != nil {
		t.Fatal(err)
	}
	first, second := <-ids, <-ids
	if first == second {
		t.Fatalf("cross-tenant point ID collision: %d", first)
	}
}

func TestQdrantTransportErrorDoesNotLeakURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	_, err = client.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if err == nil || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("transport error leaked URL: %v", err)
	}
}

func TestQdrantBodyTimeoutPreservesSentinel(t *testing.T) {
	for _, operation := range []string{"list", "upsert"} {
		t.Run(operation, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				time.Sleep(100 * time.Millisecond)
			}))
			defer server.Close()
			httpClient := server.Client()
			httpClient.Timeout = 20 * time.Millisecond
			client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: httpClient})
			if err != nil {
				t.Fatal(err)
			}
			if operation == "list" {
				_, err = client.ListChunks(context.Background(), "tenant-a", "alice", 10)
			} else {
				err = client.UpsertChunks(context.Background(), []rag.Chunk{{ChunkID: "a", TenantID: "tenant-a", Embedding: []float32{0.1}}})
			}
			if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), server.URL) {
				t.Fatalf("body timeout = %v", err)
			}
		})
	}
}

func TestQdrantAcceptsBoundedLargeVectorPage(t *testing.T) {
	points := make([]map[string]any, 100)
	for index := range points {
		points[index] = map[string]any{
			"id": index + 1, "vector": []float32{0.1},
			"payload": map[string]any{"chunk_id": fmt.Sprintf("chunk-%d", index), "tenant_id": "tenant-a", "text": strings.Repeat("x", 12000)},
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"points": points, "next_page_offset": nil}})
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	chunks, err := client.ListChunks(context.Background(), "tenant-a", "alice", 100)
	if err != nil || len(chunks) != 100 {
		t.Fatalf("large bounded page chunks=%d err=%v", len(chunks), err)
	}
}

func TestQdrantHonorsHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`{"result":{}}`))
	}))
	defer server.Close()
	httpClient := server.Client()
	httpClient.Timeout = 20 * time.Millisecond
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: httpClient})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListChunks(context.Background(), "tenant-a", "alice", 10); err == nil {
		t.Fatal("expected bounded HTTP timeout")
	}
}

func TestQdrantEnsureCollection(t *testing.T) {
	var gets, puts atomic.Int32
	created := atomic.Bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/collections/knowledge":
			gets.Add(1)
			if created.Load() {
				_, _ = w.Write([]byte(`{"result":{"exists":true}}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":{"error":"Not found"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/collections/knowledge":
			puts.Add(1)
			if created.Load() {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"status":{"error":"already exists"}}`))
				return
			}
			var body struct {
				Vectors struct {
					Size     int    `json:"size"`
					Distance string `json:"distance"`
				} `json:"vectors"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Vectors.Size != 64 || body.Vectors.Distance != "Cosine" {
				t.Fatalf("create body = %+v", body.Vectors)
			}
			created.Store(true)
			_, _ = w.Write([]byte(`{"result":true,"status":"ok"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureCollection(context.Background(), 64); err != nil || gets.Load() != 1 || puts.Load() != 1 {
		t.Fatalf("create = %v gets=%d puts=%d", err, gets.Load(), puts.Load())
	}
	if err := client.EnsureCollection(context.Background(), 64); err != nil || gets.Load() != 2 || puts.Load() != 1 {
		t.Fatalf("idempotent ensure = %v gets=%d puts=%d", err, gets.Load(), puts.Load())
	}
	if err := client.EnsureCollection(context.Background(), 0); err == nil {
		t.Fatal("invalid dimension accepted")
	}
}

func TestQdrantEnsureCollectionToleratesCreateRace(t *testing.T) {
	var gets, puts atomic.Int32
	exists := atomic.Bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			gets.Add(1)
			if exists.Load() {
				_, _ = w.Write([]byte(`{"result":{"exists":true}}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			puts.Add(1)
			exists.Store(true)
			// 另一个实例抢先创建：冲突但集合最终存在。
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"status":{"error":"already exists"}}`))
		}
	}))
	defer server.Close()
	client, err := qdrant.New(qdrant.Config{BaseURL: server.URL, Collection: "knowledge", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureCollection(context.Background(), 64); err != nil {
		t.Fatalf("race tolerated = %v", err)
	}
	if gets.Load() != 2 {
		t.Fatalf("confirming GET missing: %d", gets.Load())
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
