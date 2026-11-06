package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go-ai-agent/internal/llm"
)

const defaultMaxResponseBytes int64 = 4 << 20

type Config struct {
	BaseURL          string
	APIKey           string
	Model            string
	HTTPClient       *http.Client
	Timeout          time.Duration
	MaxRetries       int
	MaxResponseBytes int64
	RetryBaseDelay   time.Duration
	RetryMaxDelay    time.Duration
}

type Client struct {
	baseURL          string
	apiKey           string
	model            string
	httpClient       *http.Client
	maxResponseBytes int64
	retry            llm.RetryPolicy
}

func NewClient(cfg Config) (*Client, error) {
	parsed, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("openai: invalid base URL")
	}
	if cfg.APIKey == "" || cfg.Model == "" {
		return nil, fmt.Errorf("openai: API key and model are required")
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = defaultMaxResponseBytes
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout}
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = 200 * time.Millisecond
	}
	if cfg.RetryMaxDelay <= 0 {
		cfg.RetryMaxDelay = 2 * time.Second
	}
	return &Client{
		baseURL:          strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:           cfg.APIKey,
		model:            cfg.Model,
		httpClient:       cfg.HTTPClient,
		maxResponseBytes: cfg.MaxResponseBytes,
		retry: llm.RetryPolicy{
			MaxRetries: cfg.MaxRetries,
			BaseDelay:  cfg.RetryBaseDelay,
			MaxDelay:   cfg.RetryMaxDelay,
		},
	}, nil
}

func (c *Client) Chat(ctx context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	var response llm.ChatResponse
	err := c.retry.Do(ctx, func() error {
		var err error
		response, err = c.chatOnce(ctx, req)
		return err
	})
	return response, err
}

func (c *Client) chatOnce(ctx context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	resp, err := c.do(ctx, req)
	if err != nil {
		return llm.ChatResponse{}, err
	}
	defer resp.Body.Close()

	body, err := readLimited(resp.Body, c.maxResponseBytes)
	if err != nil {
		return llm.ChatResponse{}, err
	}
	var wire chatResponseWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return llm.ChatResponse{}, protocolError("decode chat response", err)
	}
	if len(wire.Choices) == 0 {
		return llm.ChatResponse{}, protocolError("decode chat response", errors.New("response has no choices"))
	}
	return llm.ChatResponse{
		ID:           wire.ID,
		Model:        wire.Model,
		Created:      wire.Created,
		Message:      wire.Choices[0].Message,
		FinishReason: wire.Choices[0].FinishReason,
		Usage:        wire.Usage,
	}, nil
}

func (c *Client) do(ctx context.Context, req llm.ChatRequest) (*http.Response, error) {
	if req.Model == "" {
		req.Model = c.model
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, &llm.Error{Op: "encode request", Kind: llm.ErrorInvalidRequest, Err: err}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, &llm.Error{Op: "create request", Kind: llm.ErrorInvalidRequest, Err: err}
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			kind := llm.ErrorTimeout
			if errors.Is(ctxErr, context.Canceled) {
				kind = llm.ErrorCanceled
			}
			return nil, &llm.Error{Op: "request", Kind: kind, Err: ctxErr}
		}
		kind := llm.ErrorUpstream
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			kind = llm.ErrorTimeout
		}
		return nil, &llm.Error{Op: "request", Kind: kind, Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, c.statusError(resp)
	}
	return resp, nil
}

func (c *Client) statusError(resp *http.Response) error {
	body, _ := readLimited(resp.Body, 64<<10)
	var wire struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &wire)
	message := strings.TrimSpace(wire.Error.Message)
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	kind := llm.ErrorUpstream
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		kind = llm.ErrorRateLimit
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		kind = llm.ErrorAuthentication
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		kind = llm.ErrorInvalidRequest
	}
	return &llm.Error{
		Op:         "request",
		Kind:       kind,
		StatusCode: resp.StatusCode,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		Err:        errors.New(message),
	}
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, &llm.Error{Op: "read response", Kind: llm.ErrorUpstream, Err: err}
	}
	if int64(len(body)) > limit {
		return nil, &llm.Error{Op: "read response", Kind: llm.ErrorResponseTooLarge, Err: fmt.Errorf("response exceeds %d bytes", limit)}
	}
	return body, nil
}

func protocolError(op string, err error) error {
	return &llm.Error{Op: op, Kind: llm.ErrorProtocol, Err: err}
}

func parseRetryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

type chatResponseWire struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Choices []struct {
		Message      llm.Message `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage llm.Usage `json:"usage"`
}
