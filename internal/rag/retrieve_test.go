package rag_test

import (
	"context"
	"testing"

	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
)

func testChunks(t *testing.T) []rag.Chunk {
	t.Helper()
	return ingestDocs(t, []rag.Document{
		{ID: "cpu", Version: "v1", TenantID: "tenant-a", Title: "CPU 运行手册", Content: `## 排查
processor 热点与 throttling 排查。`},
		{ID: "database", Version: "v2", TenantID: "tenant-a", Title: "数据库连接池", Content: `## 排查
connection-pool timeout 时检查连接泄漏和慢查询。`},
		{ID: "secret", Version: "v1", TenantID: "tenant-a", AllowedSubjects: []string{"alice"}, Title: "秘密手册", Content: "internal-token 仅限 Alice。"},
		{ID: "other-tenant", Version: "v1", TenantID: "tenant-b", Title: "其他租户数据库", Content: "connection-pool timeout 不应返回。"},
	})
}

func ingestDocs(t *testing.T, documents []rag.Document) []rag.Chunk {
	t.Helper()
	chunks, err := rag.Ingest(context.Background(), mock.Embedder{}, documents)
	if err != nil {
		t.Fatal(err)
	}
	return chunks
}

func TestHybridSearchAndTenantIsolation(t *testing.T) {
	retriever := rag.NewRetriever(testChunks(t), mock.Embedder{}, mock.Reranker{})
	results, err := retriever.Search(context.Background(), rag.SearchRequest{
		Query: "connection-pool timeout 怎么处理", TenantID: "tenant-a", Subject: "bob", Mode: rag.ModeHybrid, TopK: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 || results[0].Chunk.DocumentID != "database" {
		t.Fatalf("results = %+v", results)
	}
	for _, result := range results {
		if result.Chunk.TenantID != "tenant-a" || result.Chunk.DocumentID == "secret" {
			t.Fatalf("ACL leak: %+v", result.Chunk)
		}
	}
}

func TestSubjectACLAndNoAnswer(t *testing.T) {
	chunks := testChunks(t)
	retriever := rag.NewRetriever(chunks, mock.Embedder{}, nil)
	allowed, err := retriever.Search(context.Background(), rag.SearchRequest{Query: "internal-token", TenantID: "tenant-a", Subject: "alice"})
	if err != nil || len(allowed) == 0 || allowed[0].Chunk.DocumentID != "secret" {
		t.Fatalf("allowed = %+v, error = %v", allowed, err)
	}
	denied, err := retriever.Search(context.Background(), rag.SearchRequest{Query: "internal-token", TenantID: "tenant-a", Subject: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range denied {
		if result.Chunk.DocumentID == "secret" {
			t.Fatal("restricted document leaked")
		}
	}
	crossTenant, _ := retriever.Search(context.Background(), rag.SearchRequest{Query: "internal-token", TenantID: "tenant-c", Subject: "alice"})
	if len(crossTenant) != 0 {
		t.Fatal("cross-tenant document leaked")
	}
}
