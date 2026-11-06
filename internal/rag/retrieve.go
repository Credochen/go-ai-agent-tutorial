package rag

import (
	"context"
	"fmt"
	"math"
	"sort"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/textutil"

	"go.opentelemetry.io/otel/attribute"
)

type Mode string

const (
	ModeVector Mode = "vector"
	ModeBM25   Mode = "bm25"
	ModeHybrid Mode = "hybrid"
)

type SearchRequest struct {
	Query    string
	TenantID string
	Subject  string
	Mode     Mode
	TopK     int
}

type SearchResult struct {
	Chunk Chunk
	Score float64
}

type Retriever struct {
	chunks   []Chunk
	embedder llm.Embedder
	reranker llm.Reranker
}

func NewRetriever(chunks []Chunk, embedder llm.Embedder, reranker llm.Reranker) *Retriever {
	return &Retriever{chunks: chunks, embedder: embedder, reranker: reranker}
}

func (r *Retriever) Search(ctx context.Context, req SearchRequest) (output []SearchResult, err error) {
	if req.TopK <= 0 {
		req.TopK = 5
	}
	if req.Mode == "" {
		req.Mode = ModeHybrid
	}
	ctx, span := observability.Start(ctx, "rag.search",
		attribute.String("rag.mode", safeSearchMode(req.Mode)), attribute.Int("rag.top_k", req.TopK),
	)
	defer func() {
		span.SetAttributes(attribute.Int("rag.result_count", len(output)))
		observability.Finish(span, err)
	}()
	candidates := make([]Chunk, 0, len(r.chunks))
	byID := make(map[string]Chunk)
	for _, chunk := range r.chunks {
		if canAccess(chunk, req.TenantID, req.Subject) {
			candidates = append(candidates, chunk)
			byID[chunk.ChunkID] = chunk
		}
	}
	span.SetAttributes(attribute.Int("rag.candidate_count", len(candidates)))
	if len(candidates) == 0 {
		return nil, nil
	}
	scores := make(map[string]float64)
	if req.Mode == ModeVector || req.Mode == ModeHybrid {
		embedded, err := r.embedder.Embed(ctx, llm.EmbedRequest{Model: "embedding", Input: []string{req.Query}})
		if err != nil {
			return nil, err
		}
		if len(embedded.Embeddings) != 1 {
			return nil, fmt.Errorf("query embedding count = %d, want 1", len(embedded.Embeddings))
		}
		ranked := rankByScore(candidates, func(chunk Chunk) float64 {
			return cosine(embedded.Embeddings[0], chunk.Embedding)
		}, true)
		mergeRRF(scores, ranked)
	}
	if req.Mode == ModeBM25 || req.Mode == ModeHybrid {
		bm25 := newBM25(candidates, req.Query)
		ranked := rankByScore(candidates, bm25.score, false)
		mergeRRF(scores, ranked)
	}
	results := sortedResults(scores, byID)
	if r.reranker != nil && len(results) > 0 {
		limit := min(len(results), max(req.TopK*4, req.TopK))
		documents := make([]llm.RerankDocument, limit)
		for i := 0; i < limit; i++ {
			documents[i] = llm.RerankDocument{ID: results[i].Chunk.ChunkID, Text: results[i].Chunk.Text}
		}
		reranked, err := r.reranker.Rerank(ctx, llm.RerankRequest{Query: req.Query, Documents: documents})
		if err != nil {
			return nil, err
		}
		boost := make(map[string]float64, len(reranked))
		for _, item := range reranked {
			boost[item.DocumentID] = item.Score
		}
		for i := range results {
			results[i].Score += boost[results[i].Chunk.ChunkID]
		}
		sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	}
	filtered := results[:0]
	for _, result := range results {
		if canAccess(result.Chunk, req.TenantID, req.Subject) {
			filtered = append(filtered, result)
		}
		if len(filtered) == req.TopK {
			break
		}
	}
	return filtered, nil
}

func safeSearchMode(mode Mode) string {
	switch mode {
	case ModeVector, ModeBM25, ModeHybrid:
		return string(mode)
	default:
		return "_unknown"
	}
}

func canAccess(chunk Chunk, tenantID, subject string) bool {
	if chunk.TenantID == "" || chunk.TenantID != tenantID {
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

type scoredChunk struct {
	chunk Chunk
	score float64
}

func rankByScore(chunks []Chunk, score func(Chunk) float64, includeZero bool) []scoredChunk {
	ranked := make([]scoredChunk, 0, len(chunks))
	for _, chunk := range chunks {
		value := score(chunk)
		if includeZero || value > 0 {
			ranked = append(ranked, scoredChunk{chunk: chunk, score: value})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	return ranked
}

func mergeRRF(target map[string]float64, ranked []scoredChunk) {
	for i, item := range ranked {
		target[item.chunk.ChunkID] += 1.0 / (60.0 + float64(i+1))
	}
}

func sortedResults(scores map[string]float64, chunks map[string]Chunk) []SearchResult {
	results := make([]SearchResult, 0, len(scores))
	for id, score := range scores {
		results = append(results, SearchResult{Chunk: chunks[id], Score: score})
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].Chunk.ChunkID < results[j].Chunk.ChunkID
		}
		return results[i].Score > results[j].Score
	})
	return results
}

func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i] * b[i])
		normA += float64(a[i] * a[i])
		normB += float64(b[i] * b[i])
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / math.Sqrt(normA*normB)
}

type bm25 struct {
	chunks []Chunk
	query  []string
	df     map[string]int
	avgdl  float64
}

func newBM25(chunks []Chunk, query string) *bm25 {
	index := &bm25{chunks: chunks, query: textutil.Tokens(query), df: make(map[string]int)}
	total := 0
	for _, chunk := range chunks {
		tokens := textutil.Tokens(chunk.Text)
		total += len(tokens)
		seen := make(map[string]bool)
		for _, token := range tokens {
			if !seen[token] {
				index.df[token]++
				seen[token] = true
			}
		}
	}
	if len(chunks) > 0 {
		index.avgdl = float64(total) / float64(len(chunks))
	}
	return index
}

func (b *bm25) score(chunk Chunk) float64 {
	tokens := textutil.Tokens(chunk.Text)
	frequency := make(map[string]int)
	for _, token := range tokens {
		frequency[token]++
	}
	score := float64(0)
	for _, query := range b.query {
		freq := frequency[query]
		if freq == 0 {
			continue
		}
		df := b.df[query]
		idf := math.Log(1 + (float64(len(b.chunks)-df)+0.5)/(float64(df)+0.5))
		lengthNorm := 1.5 * (1 - 0.75 + 0.75*float64(len(tokens))/b.avgdl)
		score += idf * float64(freq) * 2.5 / (float64(freq) + lengthNorm)
	}
	return score
}
