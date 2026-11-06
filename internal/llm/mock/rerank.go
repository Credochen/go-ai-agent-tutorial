package mock

import (
	"context"
	"sort"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/textutil"
)

type Reranker struct{}

func (Reranker) Rerank(ctx context.Context, req llm.RerankRequest) ([]llm.RerankResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query := make(map[string]bool)
	for _, token := range textutil.Tokens(req.Query) {
		query[token] = true
	}
	results := make([]llm.RerankResult, 0, len(req.Documents))
	for _, document := range req.Documents {
		seen := make(map[string]bool)
		matched := 0
		for _, token := range textutil.Tokens(document.Text) {
			if query[token] && !seen[token] {
				matched++
				seen[token] = true
			}
		}
		score := float64(0)
		if len(query) > 0 {
			score = float64(matched) / float64(len(query))
		}
		results = append(results, llm.RerankResult{DocumentID: document.ID, Score: score})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	return results, nil
}
