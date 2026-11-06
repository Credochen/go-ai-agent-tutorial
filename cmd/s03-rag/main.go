package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"go-ai-agent/internal/config"
	"go-ai-agent/internal/eval"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/rag"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "rag demo:", err)
		os.Exit(1)
	}
}

func run() error {
	evaluate := flag.Bool("eval", false, "运行 50 道检索评测")
	corpusPath := flag.String("corpus", "stages/03-rag/testdata/corpus.json", "语料 JSON 路径")
	flag.Parse()
	corpus, err := rag.LoadCorpus(*corpusPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var embedder llm.Embedder
	var chatModel llm.ChatModel
	if cfg.Provider == config.ProviderMock {
		embedder = mock.Embedder{}
		chatModel = mock.DefaultChatModel()
	} else {
		chatClient, err := openai.NewClient(openai.Config{
			BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model,
			Timeout: cfg.Timeout, MaxRetries: cfg.MaxRetries,
		})
		if err != nil {
			return err
		}
		embedClient, err := openai.NewClient(openai.Config{
			BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: getenv("LLM_EMBEDDING_MODEL", cfg.Model),
			Timeout: cfg.Timeout, MaxRetries: cfg.MaxRetries,
		})
		if err != nil {
			return err
		}
		embedder = embedClient
		chatModel = chatClient
	}
	ctx := context.Background()
	chunks, err := rag.Ingest(ctx, embedder, corpus.Documents)
	if err != nil {
		return err
	}
	if *evaluate {
		for _, mode := range []rag.Mode{rag.ModeVector, rag.ModeBM25, rag.ModeHybrid} {
			retriever := rag.NewRetriever(chunks, embedder, mock.Reranker{})
			report, err := eval.EvaluateRetrieval(ctx, retriever, corpus.Questions, mode)
			if err != nil {
				return err
			}
			fmt.Printf("%s: 正确率=%.1f%% 引用率=%.1f%% P95=%s", mode, report.Accuracy*100, report.CitationRate*100, report.P95Latency)
			fmt.Println()
		}
		fmt.Println("纯 LLM 基线: 不注入证据，引用率=0.0%（不调用真实模型，避免无依据回答）")
		return nil
	}

	query := "cpu-throttle 如何处理？"
	if flag.NArg() > 0 {
		query = flag.Arg(0)
	}
	retriever := rag.NewRetriever(chunks, embedder, mock.Reranker{})
	results, err := retriever.Search(ctx, rag.SearchRequest{Query: query, TenantID: "tenant-a", Subject: "local-demo", Mode: rag.ModeHybrid, TopK: 3})
	if err != nil {
		return err
	}
	answer, err := rag.NewAnswerer(chatModel).Answer(ctx, query, results)
	if err != nil {
		return err
	}
	fmt.Println(answer.Text)
	for i, citation := range answer.Citations {
		fmt.Printf("[%d] %s@%s %s (%s)", i+1, citation.DocumentID, citation.Version, citation.Section, citation.ChunkID)
		fmt.Println()
	}
	return nil
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
