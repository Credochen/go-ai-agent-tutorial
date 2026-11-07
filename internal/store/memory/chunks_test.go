package memory_test

import (
	"context"
	"testing"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/store/memory"
)

func TestChunkUpsertRejectsBatchAtomically(t *testing.T) {
	repository := memory.New()
	chunks := []rag.Chunk{
		{ChunkID: "valid", TenantID: "tenant-a", Embedding: []float32{0.1}},
		{ChunkID: "invalid", TenantID: "tenant-a"},
	}
	if err := repository.UpsertChunks(context.Background(), chunks); err == nil {
		t.Fatal("expected invalid batch")
	}
	visible, err := repository.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if err != nil || len(visible) != 0 {
		t.Fatalf("invalid batch left partial chunks: %+v, %v", visible, err)
	}
}

func TestChunkStoreAppliesACLAndCopiesSlices(t *testing.T) {
	repository := memory.New()
	chunks := []rag.Chunk{
		{ChunkID: "b:v1:0000", DocumentID: "b", Version: "v1", TenantID: "tenant-a", Text: "public", Embedding: []float32{0.2}},
		{ChunkID: "a:v1:0000", DocumentID: "a", Version: "v1", TenantID: "tenant-a", AllowedSubjects: []string{"alice"}, Text: "private", Embedding: []float32{0.1}},
		{ChunkID: "c:v1:0000", DocumentID: "c", Version: "v1", TenantID: "tenant-b", Text: "other", Embedding: []float32{0.3}},
	}
	if err := repository.UpsertChunks(context.Background(), chunks); err != nil {
		t.Fatal(err)
	}
	chunks[0].Embedding[0] = 99
	visible, err := repository.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if err != nil || len(visible) != 2 || visible[0].ChunkID != "a:v1:0000" || visible[1].Embedding[0] != 0.2 {
		t.Fatalf("visible chunks = %+v, %v", visible, err)
	}
	visible[0].AllowedSubjects[0] = "bob"
	visible[0].Embedding[0] = 88
	fresh, _ := repository.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if fresh[0].AllowedSubjects[0] != "alice" || fresh[0].Embedding[0] != 0.1 {
		t.Fatalf("chunk result aliases storage: %+v", fresh[0])
	}
	hidden, err := repository.ListChunks(context.Background(), "tenant-a", "bob", 10)
	if err != nil || len(hidden) != 1 || hidden[0].ChunkID != "b:v1:0000" {
		t.Fatalf("hidden chunks = %+v, %v", hidden, err)
	}
	if err := repository.DeleteDocument(context.Background(), "tenant-a", "a", "v1"); err != nil {
		t.Fatal(err)
	}
	remaining, _ := repository.ListChunks(context.Background(), "tenant-a", "alice", 10)
	if len(remaining) != 1 || remaining[0].ChunkID != "b:v1:0000" {
		t.Fatalf("remaining chunks = %+v", remaining)
	}
}
