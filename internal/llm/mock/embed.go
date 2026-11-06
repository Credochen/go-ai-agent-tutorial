package mock

import (
	"context"
	"hash/fnv"
	"math"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/textutil"
)

type Embedder struct {
	Dimensions int
}

func (e Embedder) Embed(ctx context.Context, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	if err := ctx.Err(); err != nil {
		return llm.EmbedResponse{}, err
	}
	dimensions := e.Dimensions
	if dimensions <= 0 {
		dimensions = 64
	}
	response := llm.EmbedResponse{Model: req.Model, Embeddings: make([][]float32, len(req.Input))}
	for i, text := range req.Input {
		vector := make([]float32, dimensions)
		for _, token := range textutil.Tokens(text) {
			hash := fnv.New32a()
			_, _ = hash.Write([]byte(token))
			value := hash.Sum32()
			index := int(value % uint32(dimensions))
			if value&1 == 0 {
				vector[index]++
			} else {
				vector[index]--
			}
		}
		var norm float64
		for _, value := range vector {
			norm += float64(value * value)
		}
		if norm > 0 {
			scale := float32(1 / math.Sqrt(norm))
			for j := range vector {
				vector[j] *= scale
			}
		}
		response.Embeddings[i] = vector
		response.Usage.PromptTokens += len(textutil.Tokens(text))
	}
	response.Usage.TotalTokens = response.Usage.PromptTokens
	return response, nil
}
