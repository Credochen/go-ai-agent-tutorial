package rag

import (
	"context"
	"fmt"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel/attribute"
)

func Ingest(ctx context.Context, embedder llm.Embedder, documents []Document) (chunks []Chunk, err error) {
	ctx, span := observability.Start(ctx, "rag.ingest", attribute.Int("rag.document_count", len(documents)))
	defer func() {
		span.SetAttributes(attribute.Int("rag.chunk_count", len(chunks)))
		observability.Finish(span, err)
	}()
	for _, document := range documents {
		documentChunks, err := chunkDocument(document, 500)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, documentChunks...)
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("no chunks to ingest")
	}
	input := make([]string, len(chunks))
	for i := range chunks {
		input[i] = chunks[i].Text
	}
	response, err := embedder.Embed(ctx, llm.EmbedRequest{Model: "embedding", Input: input})
	if err != nil {
		return nil, fmt.Errorf("embed documents: %w", err)
	}
	if len(response.Embeddings) != len(chunks) {
		return nil, fmt.Errorf("embedding count %d does not match chunks %d", len(response.Embeddings), len(chunks))
	}
	for i := range chunks {
		chunks[i].Embedding = response.Embeddings[i]
	}
	return chunks, nil
}
