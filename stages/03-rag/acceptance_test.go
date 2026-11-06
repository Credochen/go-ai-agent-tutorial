package rag_acceptance_test

import (
	"context"
	"testing"

	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/rag"
)

func TestCorpusAndRetrievalEvaluation(t *testing.T) {
	corpus, err := rag.LoadCorpus("testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(corpus.Documents) != 30 || len(corpus.Questions) != 50 {
		t.Fatalf("documents = %d, questions = %d", len(corpus.Documents), len(corpus.Questions))
	}
	chunks, err := rag.Ingest(context.Background(), mock.Embedder{}, corpus.Documents)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []rag.Mode{rag.ModeVector, rag.ModeBM25, rag.ModeHybrid} {
		retriever := rag.NewRetriever(chunks, mock.Embedder{}, mock.Reranker{})
		report, err := eval.EvaluateRetrieval(context.Background(), retriever, corpus.Questions, mode)
		if err != nil {
			t.Fatal(err)
		}
		if report.Total != 50 || report.Correct == 0 || report.CitationRate == 0 {
			t.Fatalf("mode %s report = %+v", mode, report)
		}
		if mode == rag.ModeHybrid && report.Accuracy < 0.9 {
			t.Fatalf("hybrid accuracy = %.2f, report = %+v", report.Accuracy, report)
		}
	}
}
