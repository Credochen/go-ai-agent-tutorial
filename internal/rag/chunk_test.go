package rag_test

import (
	"context"
	"strings"
	"testing"

	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
)

func TestIngestChunksHeadingsAndMetadata(t *testing.T) {
	documents := []rag.Document{{
		ID: "runbook-1", Version: "v1", TenantID: "tenant-a", Title: "网关排查",
		AllowedSubjects: []string{"alice"},
		Content: `概述文字

## 处理步骤
第一步检查指标。

第二步检查日志。`,
	}}
	chunks, err := rag.Ingest(context.Background(), mock.Embedder{}, documents)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 || chunks[1].Section != "处理步骤" || len(chunks[0].Embedding) != 64 {
		t.Fatalf("chunks = %+v", chunks)
	}
	if chunks[0].ChunkID != "runbook-1:v1:0000" || chunks[0].AllowedSubjects[0] != "alice" {
		t.Fatalf("metadata = %+v", chunks[0])
	}
}

func TestLongContentIsNotSkipped(t *testing.T) {
	content := strings.Repeat("中", 1200)
	chunks, err := rag.Ingest(context.Background(), mock.Embedder{}, []rag.Document{{
		ID: "long", Version: "v1", TenantID: "t", Title: "长文档", Content: content,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 3 {
		t.Fatalf("chunk count = %d, want 3", len(chunks))
	}
	for i, expected := range []int{500, 500, 200} {
		parts := strings.Split(chunks[i].Text, string(rune(10)))
		if len([]rune(parts[len(parts)-1])) != expected {
			t.Fatalf("chunk %d length mismatch: %d", i, len([]rune(parts[len(parts)-1])))
		}
	}
}
