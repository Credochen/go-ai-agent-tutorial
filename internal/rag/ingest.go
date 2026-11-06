package rag

import (
	"context"
	"fmt"

	"go-ai-agent/internal/llm"
)

func Ingest(ctx context.Context, embedder llm.Embedder, documents []Document) ([]Chunk, error) {
	var chunks []Chunk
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
