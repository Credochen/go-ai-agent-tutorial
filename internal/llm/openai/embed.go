package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"go-ai-agent/internal/llm"
)

func (c *Client) Embed(ctx context.Context, req llm.EmbedRequest) (response llm.EmbedResponse, err error) {
	if req.Model == "" {
		req.Model = c.model
	}
	err = c.retry.Do(ctx, func() error {
		body, marshalErr := json.Marshal(req)
		if marshalErr != nil {
			return &llm.Error{Op: "encode embeddings", Kind: llm.ErrorInvalidRequest, Err: marshalErr}
		}
		httpReq, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/embeddings", bytes.NewReader(body))
		if requestErr != nil {
			return &llm.Error{Op: "create embeddings", Kind: llm.ErrorInvalidRequest, Err: requestErr}
		}
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
		httpReq.Header.Set("Content-Type", "application/json")
		resp, doErr := c.httpClient.Do(httpReq)
		if doErr != nil {
			return &llm.Error{Op: "embeddings", Kind: llm.ErrorUpstream, Err: doErr}
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return c.statusError(resp)
		}
		body, doErr = readLimited(resp.Body, c.maxResponseBytes)
		if doErr != nil {
			return doErr
		}
		var wire struct {
			Model string `json:"model"`
			Data  []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
			Usage llm.Usage `json:"usage"`
		}
		if doErr = json.Unmarshal(body, &wire); doErr != nil {
			return protocolError("decode embeddings", doErr)
		}
		if len(wire.Data) != len(req.Input) {
			return protocolError("decode embeddings", errEmbeddingCount)
		}
		sort.Slice(wire.Data, func(i, j int) bool { return wire.Data[i].Index < wire.Data[j].Index })
		response = llm.EmbedResponse{Model: wire.Model, Usage: wire.Usage, Embeddings: make([][]float32, len(wire.Data))}
		for i, item := range wire.Data {
			response.Embeddings[i] = item.Embedding
		}
		return nil
	})
	return response, err
}

var errEmbeddingCount = &embeddingCountError{}

type embeddingCountError struct{}

func (*embeddingCountError) Error() string { return "embedding count does not match input" }
