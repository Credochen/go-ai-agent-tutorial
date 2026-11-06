package eval

import (
	"context"
	"sort"
	"time"

	"go-ai-agent/internal/rag"
)

type RetrievalReport struct {
	Mode         rag.Mode
	Total        int
	Correct      int
	Accuracy     float64
	CitationRate float64
	P95Latency   time.Duration
}

func EvaluateRetrieval(ctx context.Context, retriever *rag.Retriever, questions []rag.Question, mode rag.Mode) (RetrievalReport, error) {
	report := RetrievalReport{Mode: mode, Total: len(questions)}
	latencies := make([]time.Duration, 0, len(questions))
	for _, question := range questions {
		started := time.Now()
		results, err := retriever.Search(ctx, rag.SearchRequest{
			Query: question.Query, TenantID: "tenant-a", Subject: "evaluator", Mode: mode, TopK: 5,
		})
		latencies = append(latencies, time.Since(started))
		if err != nil {
			return report, err
		}
		for _, result := range results {
			if result.Chunk.DocumentID == question.DocumentID {
				report.Correct++
				break
			}
		}
	}
	if report.Total > 0 {
		report.Accuracy = float64(report.Correct) / float64(report.Total)
		report.CitationRate = report.Accuracy
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		index := max(0, (95*len(latencies)+99)/100-1)
		report.P95Latency = latencies[index]
	}
	return report, nil
}
