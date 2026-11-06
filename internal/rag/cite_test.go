package rag_test

import (
	"context"
	"strings"
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
)

func TestAnswerIncludesTraceableCitations(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "检查连接泄漏 [1]"}}})
	answerer := rag.NewAnswerer(model)
	results := []rag.SearchResult{{Chunk: rag.Chunk{DocumentID: "db", Version: "v2", Section: "排查", ChunkID: "db:v2:0000", Text: "检查连接池"}}}
	answer, err := answerer.Answer(context.Background(), "连接池异常", results)
	if err != nil || len(answer.Citations) != 1 || answer.Citations[0].ChunkID != "db:v2:0000" {
		t.Fatalf("answer = %+v, error = %v", answer, err)
	}
}

func TestAnswerRejectsInvalidCitation(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Content: "错误引用 [99]"}}})
	_, err := rag.NewAnswerer(model).Answer(context.Background(), "q", []rag.SearchResult{{Chunk: rag.Chunk{ChunkID: "one", Text: "evidence"}}})
	if err == nil || !strings.Contains(err.Error(), "invalid citation") {
		t.Fatalf("error = %v", err)
	}
}

func TestAnswerWarnsAboutVersionConflict(t *testing.T) {
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Content: "存在版本差异 [1]"}}})
	results := []rag.SearchResult{
		{Chunk: rag.Chunk{DocumentID: "db", Version: "v1", ChunkID: "old", Text: "old"}},
		{Chunk: rag.Chunk{DocumentID: "db", Version: "v2", ChunkID: "new", Text: "new"}},
	}
	answer, err := rag.NewAnswerer(model).Answer(context.Background(), "q", results)
	if err != nil || !strings.Contains(answer.Text, "不同版本") {
		t.Fatalf("answer = %+v, error = %v", answer, err)
	}
}

func TestAnswerWithoutEvidenceDoesNotCallModel(t *testing.T) {
	model := mock.DefaultChatModel()
	answer, err := rag.NewAnswerer(model).Answer(context.Background(), "unknown", nil)
	if err != nil || !strings.Contains(answer.Text, "没有足够证据") || len(model.Requests()) != 0 {
		t.Fatalf("answer = %+v, error = %v", answer, err)
	}
}
