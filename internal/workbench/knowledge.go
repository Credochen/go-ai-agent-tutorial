package workbench

import (
	"context"
	"errors"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/rag"
)

type ChunkStore interface {
	UpsertChunks(context.Context, []rag.Chunk) error
	ListChunks(context.Context, string, string, int) ([]rag.Chunk, error)
	DeleteDocument(context.Context, string, string, string) error
}

type KnowledgeEngine interface {
	Ask(context.Context, string, int) (rag.Answer, error)
}

type KnowledgeService struct {
	chunks   ChunkStore
	embedder llm.Embedder
	answerer *rag.Answerer
}

func NewKnowledgeService(chunks ChunkStore, embedder llm.Embedder, model llm.ChatModel) *KnowledgeService {
	return &KnowledgeService{chunks: chunks, embedder: embedder, answerer: rag.NewAnswerer(model)}
}

func (s *KnowledgeService) Ingest(ctx context.Context, documents []rag.Document) error {
	chunks, err := rag.Ingest(ctx, s.embedder, documents)
	if err != nil {
		return err
	}
	return s.chunks.UpsertChunks(ctx, chunks)
}

func (s *KnowledgeService) Ask(ctx context.Context, query string, topK int) (rag.Answer, error) {
	actor, ok := identity.FromContext(ctx)
	if !ok {
		return rag.Answer{}, identity.ErrUnauthenticated
	}
	chunks, err := s.chunks.ListChunks(ctx, actor.TenantID, actor.Subject, 10000)
	if err != nil {
		return rag.Answer{}, err
	}
	retriever := rag.NewRetriever(chunks, s.embedder, nil)
	results, err := retriever.Search(ctx, rag.SearchRequest{
		Query: query, TenantID: actor.TenantID, Subject: actor.Subject, Mode: rag.ModeHybrid, TopK: topK,
	})
	if err != nil {
		return rag.Answer{}, err
	}
	return s.answerer.Answer(ctx, query, results)
}

var errKnowledgeUnavailable = errors.New("workbench: knowledge engine unavailable")
