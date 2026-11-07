package qdrant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/security"
)

type Config struct {
	BaseURL          string
	Collection       string
	HTTPClient       *http.Client
	Internal         bool
	MaxChunks        int
	MaxResponseBytes int64
}

type Store struct {
	baseURL          string
	collection       string
	client           *http.Client
	maxChunks        int
	maxResponseBytes int64
}

func New(config Config) (*Store, error) {
	if config.BaseURL == "" || config.Collection == "" || strings.ContainsAny(config.Collection, "/?#") {
		return nil, errors.New("qdrant: invalid configuration")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{}
	}
	if config.HTTPClient.Timeout <= 0 {
		config.HTTPClient.Timeout = 5 * time.Second
	}
	var err error
	if config.Internal {
		config.HTTPClient, err = security.NewInternalOutboundClient(config.BaseURL, config.HTTPClient)
	} else {
		config.HTTPClient, err = security.NewOutboundClient(config.BaseURL, config.HTTPClient)
	}
	if err != nil {
		return nil, err
	}
	if config.MaxChunks <= 0 || config.MaxChunks > 10000 {
		config.MaxChunks = 1000
	}
	if config.MaxResponseBytes <= 0 || config.MaxResponseBytes > 64<<20 {
		config.MaxResponseBytes = 8 << 20
	}
	return &Store{
		baseURL: strings.TrimRight(config.BaseURL, "/"), collection: config.Collection,
		client: config.HTTPClient, maxChunks: config.MaxChunks, maxResponseBytes: config.MaxResponseBytes,
	}, nil
}

type chunkPayload struct {
	DocumentID      string   `json:"document_id"`
	Version         string   `json:"version"`
	Section         string   `json:"section"`
	ChunkID         string   `json:"chunk_id"`
	TenantID        string   `json:"tenant_id"`
	AllowedSubjects []string `json:"allowed_subjects,omitempty"`
	Text            string   `json:"text"`
}

type point struct {
	ID      uint64       `json:"id"`
	Vector  []float32    `json:"vector"`
	Payload chunkPayload `json:"payload"`
}

func (s *Store) UpsertChunks(ctx context.Context, chunks []rag.Chunk) error {
	points := make([]point, 0, len(chunks))
	dimension := 0
	for _, chunk := range chunks {
		if chunk.ChunkID == "" || chunk.TenantID == "" || len(chunk.Embedding) == 0 {
			return errors.New("qdrant: invalid chunk")
		}
		if dimension == 0 {
			dimension = len(chunk.Embedding)
		}
		if len(chunk.Embedding) != dimension {
			return errors.New("qdrant: inconsistent vector dimension")
		}
		for _, value := range chunk.Embedding {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return errors.New("qdrant: invalid vector")
			}
		}
		points = append(points, point{ID: pointID(chunk.TenantID, chunk.ChunkID), Vector: chunk.Embedding, Payload: payloadFromChunk(chunk)})
	}
	if len(points) == 0 {
		return nil
	}
	for start := 0; start < len(points); start += 100 {
		end := min(start+100, len(points))
		if err := s.do(ctx, http.MethodPut, "/points?wait=true", map[string]any{"points": points[start:end]}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListChunks(ctx context.Context, tenantID, subject string, limit int) ([]rag.Chunk, error) {
	if tenantID == "" || subject == "" {
		return nil, errors.New("qdrant: tenant and subject are required")
	}
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, s.maxChunks)
	chunks := make([]rag.Chunk, 0, limit)
	var offset json.RawMessage
	for len(chunks) < limit {
		pageLimit := min(64, limit-len(chunks))
		request := map[string]any{
			"filter": tenantFilter(tenantID), "limit": pageLimit,
			"with_payload": true, "with_vector": true,
		}
		if len(offset) > 0 {
			request["offset"] = offset
		}
		var response struct {
			Result struct {
				Points         []point         `json:"points"`
				NextPageOffset json.RawMessage `json:"next_page_offset"`
			} `json:"result"`
		}
		if err := s.do(ctx, http.MethodPost, "/points/scroll", request, &response); err != nil {
			return nil, err
		}
		for _, item := range response.Result.Points {
			chunk := chunkFromPayload(item.Payload)
			chunk.Embedding = append([]float32(nil), item.Vector...)
			if canAccess(chunk, tenantID, subject) {
				chunks = append(chunks, chunk)
				if len(chunks) == limit {
					break
				}
			}
		}
		offset = response.Result.NextPageOffset
		if len(offset) == 0 || bytes.Equal(offset, []byte("null")) || len(response.Result.Points) == 0 {
			break
		}
	}
	return chunks, nil
}

// EnsureCollection creates the vector collection with the given dimension if
// it does not exist yet. It is idempotent and tolerates a concurrent create
// by another instance (409 followed by a confirming lookup).
func (s *Store) EnsureCollection(ctx context.Context, dimension int) error {
	if dimension <= 0 {
		return errors.New("qdrant: invalid vector dimension")
	}
	if err := s.collectionExists(ctx); err == nil {
		return nil
	} else if !errors.Is(err, errCollectionMissing) {
		return err
	}
	if err := s.do(ctx, http.MethodPut, "", map[string]any{
		"vectors": map[string]any{"size": dimension, "distance": "Cosine"},
	}, nil); err == nil {
		return nil
	}
	// The PUT may have raced another deploy; succeed when the collection now exists.
	return s.collectionExists(ctx)
}

func (s *Store) collectionExists(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/collections/"+url.PathEscape(s.collection), nil)
	if err != nil {
		return errors.New("qdrant: create request failed")
	}
	response, err := s.client.Do(request)
	if err != nil {
		return errors.New("qdrant: request failed")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusNotFound {
		if response.StatusCode == http.StatusNotFound {
			return errCollectionMissing
		}
		return nil
	}
	return errors.New("qdrant: upstream error")
}

var errCollectionMissing = errors.New("qdrant: collection missing")

func (s *Store) DeleteDocument(ctx context.Context, tenantID, documentID, version string) error {
	if tenantID == "" || documentID == "" || version == "" {
		return errors.New("qdrant: tenant, document and version are required")
	}
	filter := map[string]any{"must": []any{
		match("tenant_id", tenantID), match("document_id", documentID), match("version", version),
	}}
	return s.do(ctx, http.MethodPost, "/points/delete", map[string]any{"filter": filter}, nil)
}

func (s *Store) do(ctx context.Context, method, suffix string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return errors.New("qdrant: encode request failed")
	}
	request, err := http.NewRequestWithContext(ctx, method, s.baseURL+"/collections/"+url.PathEscape(s.collection)+suffix, bytes.NewReader(body))
	if err != nil {
		return errors.New("qdrant: create request failed")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("qdrant: request failed: %w", context.Canceled)
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return fmt.Errorf("qdrant: request failed: %w", context.DeadlineExceeded)
		}
		return errors.New("qdrant: request failed")
	}
	defer response.Body.Close()
	limit := s.maxResponseBytes
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		limit = 4096
	}
	data, err := readResponse(response.Body, limit)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("qdrant: upstream error")
	}
	if output == nil {
		return nil
	}
	if err := json.Unmarshal(data, output); err != nil {
		return errors.New("qdrant: invalid upstream response")
	}
	return nil
}

func readResponse(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("qdrant: response failed: %w", context.Canceled)
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return nil, fmt.Errorf("qdrant: response failed: %w", context.DeadlineExceeded)
		}
		return nil, errors.New("qdrant: invalid upstream response")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("qdrant: response too large")
	}
	return data, nil
}

func pointID(tenantID, chunkID string) uint64 {
	digest := sha256.Sum256([]byte(tenantID + "\x00" + chunkID))
	id := binary.BigEndian.Uint64(digest[:8]) & uint64(math.MaxInt64)
	if id == 0 {
		return 1
	}
	return id
}

func tenantFilter(tenantID string) map[string]any {
	return map[string]any{"must": []any{match("tenant_id", tenantID)}}
}

func match(key, value string) map[string]any {
	return map[string]any{"key": key, "match": map[string]any{"value": value}}
}

func payloadFromChunk(chunk rag.Chunk) chunkPayload {
	return chunkPayload{
		DocumentID: chunk.DocumentID, Version: chunk.Version, Section: chunk.Section,
		ChunkID: chunk.ChunkID, TenantID: chunk.TenantID,
		AllowedSubjects: append([]string(nil), chunk.AllowedSubjects...), Text: chunk.Text,
	}
}

func chunkFromPayload(payload chunkPayload) rag.Chunk {
	return rag.Chunk{
		DocumentID: payload.DocumentID, Version: payload.Version, Section: payload.Section,
		ChunkID: payload.ChunkID, TenantID: payload.TenantID,
		AllowedSubjects: append([]string(nil), payload.AllowedSubjects...), Text: payload.Text,
	}
}

func canAccess(chunk rag.Chunk, tenantID, subject string) bool {
	if chunk.TenantID == "" || chunk.TenantID != tenantID || chunk.ChunkID == "" {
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
