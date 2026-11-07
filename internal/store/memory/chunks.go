package memory

import (
	"context"
	"sort"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/store"
)

func (s *Store) UpsertChunks(_ context.Context, chunks []rag.Chunk) error {
	for _, chunk := range chunks {
		if chunk.ChunkID == "" || chunk.TenantID == "" || len(chunk.Embedding) == 0 {
			return store.ErrInvalid
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, chunk := range chunks {
		s.chunks[s.key(chunk.TenantID, chunk.ChunkID)] = cloneChunk(chunk)
	}
	return nil
}

func (s *Store) ListChunks(_ context.Context, tenantID, subject string, limit int) ([]rag.Chunk, error) {
	if tenantID == "" || subject == "" {
		return nil, store.ErrInvalid
	}
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	chunks := make([]rag.Chunk, 0)
	for _, chunk := range s.chunks {
		if canAccess(chunk, tenantID, subject) {
			chunks = append(chunks, cloneChunk(chunk))
		}
	}
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].ChunkID < chunks[j].ChunkID })
	if len(chunks) > limit {
		chunks = chunks[:limit]
	}
	return chunks, nil
}

func (s *Store) DeleteDocument(_ context.Context, tenantID, documentID, version string) error {
	if tenantID == "" || documentID == "" || version == "" {
		return store.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, chunk := range s.chunks {
		if chunk.TenantID == tenantID && chunk.DocumentID == documentID && chunk.Version == version {
			delete(s.chunks, key)
		}
	}
	return nil
}

func cloneChunk(chunk rag.Chunk) rag.Chunk {
	chunk.AllowedSubjects = append([]string(nil), chunk.AllowedSubjects...)
	chunk.Embedding = append([]float32(nil), chunk.Embedding...)
	return chunk
}

func canAccess(chunk rag.Chunk, tenantID, subject string) bool {
	if chunk.TenantID != tenantID {
		return false
	}
	if len(chunk.AllowedSubjects) == 0 {
		return true
	}
	for _, allowed := range chunk.AllowedSubjects {
		if allowed == subject {
			return true
		}
	}
	return false
}
