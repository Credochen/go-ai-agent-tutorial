package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/metrics"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/session"
)

const maxRequestBytes = 1 << 20

type Model interface {
	llm.ChatModel
	llm.StreamChatModel
}

type Handler struct {
	model          Model
	sessions       *session.Memory
	logger         *metrics.Logger
	maxTokens      int
	requestTimeout time.Duration
	streamTimeout  time.Duration
}

type chatRequest struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

type chatResponse struct {
	SessionID string           `json:"session_id"`
	TraceID   string           `json:"trace_id"`
	Response  llm.ChatResponse `json:"response"`
}

func NewHandler(model Model, sessions *session.Memory, logger *metrics.Logger, maxTokens int) *Handler {
	if sessions == nil {
		sessions = session.NewMemory()
	}
	if logger == nil {
		logger = metrics.NewLogger(nil)
	}
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	return &Handler{
		model: model, sessions: sessions, logger: logger, maxTokens: maxTokens,
		requestTimeout: 30 * time.Second, streamTimeout: 5 * time.Minute,
	}
}

func (h *Handler) WithRequestTimeout(timeout time.Duration) *Handler {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	h.requestTimeout = timeout
	return h
}

func (h *Handler) WithStreamTimeout(timeout time.Duration) *Handler {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	h.streamTimeout = timeout
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	timeout := h.requestTimeout
	if r.URL.Path == "/chat/stream" {
		timeout = h.streamTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	}
	r = r.WithContext(ctx)
	traceID := requestTraceID(r)
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, traceID, http.StatusMethodNotAllowed, llm.ErrorInvalidRequest)
		return
	}
	switch r.URL.Path {
	case "/chat":
		h.chat(w, r)
	case "/chat/stream":
		h.stream(w, r)
	default:
		writeError(w, traceID, http.StatusNotFound, llm.ErrorInvalidRequest)
	}
}

func (h *Handler) chat(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	req, traceID, err := h.decodeRequest(w, r)
	if err != nil {
		return
	}
	messages := h.requestMessages(req)
	resp, err := h.model.Chat(r.Context(), llm.ChatRequest{Messages: session.Trim(messages, h.maxTokens)})
	if err != nil {
		h.fail(w, r, started, traceID, err)
		return
	}
	h.sessions.Append(req.SessionID, llm.Message{Role: llm.RoleUser, Content: req.Message}, resp.Message)
	h.logger.Log(r.Context(), metrics.Event{TraceID: traceID, Operation: "chat", Duration: time.Since(started), Usage: resp.Usage, StatusCode: http.StatusOK})
	writeJSON(w, http.StatusOK, chatResponse{SessionID: req.SessionID, TraceID: traceID, Response: resp})
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	req, traceID, err := h.decodeRequest(w, r)
	if err != nil {
		return
	}
	messages := h.requestMessages(req)
	stream, err := h.model.Stream(r.Context(), llm.ChatRequest{Messages: session.Trim(messages, h.maxTokens)})
	if err != nil {
		h.fail(w, r, started, traceID, err)
		return
	}
	defer stream.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Session-ID", req.SessionID)
	w.Header().Set("X-Trace-ID", traceID)
	w.WriteHeader(http.StatusOK)
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}

	var content strings.Builder
	var usage llm.Usage
	for {
		chunk, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			h.sessions.Append(req.SessionID, llm.Message{Role: llm.RoleUser, Content: req.Message}, llm.Message{Role: llm.RoleAssistant, Content: content.String()})
			fmt.Fprintln(w, "data: [DONE]")
			fmt.Fprintln(w)
			flusher.Flush()
			h.logger.Log(r.Context(), metrics.Event{TraceID: traceID, Operation: "stream", Duration: time.Since(started), Usage: usage, StatusCode: http.StatusOK})
			return
		}
		if recvErr != nil {
			h.logger.Log(r.Context(), metrics.Event{TraceID: traceID, Operation: "stream", Duration: time.Since(started), Usage: usage, ErrorKind: llm.KindOf(recvErr), StatusCode: http.StatusBadGateway})
			if r.Context().Err() == nil {
				fmt.Fprintln(w, "event: error")
				errorBody, _ := json.Marshal(map[string]string{"error_kind": string(llm.KindOf(recvErr))})
				fmt.Fprintln(w, "data: "+string(errorBody))
				fmt.Fprintln(w)
				flusher.Flush()
			}
			return
		}
		content.WriteString(chunk.Delta.Content)
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		body, marshalErr := json.Marshal(chunk)
		if marshalErr != nil {
			return
		}
		fmt.Fprintln(w, "data: "+string(body))
		fmt.Fprintln(w)
		flusher.Flush()
	}
}

func requestTraceID(r *http.Request) string {
	if traceID := observability.TraceID(r.Context()); traceID != "" {
		return traceID
	}
	traceID, _ := session.NewID()
	return traceID
}

func (h *Handler) decodeRequest(w http.ResponseWriter, r *http.Request) (chatRequest, string, error) {
	traceID := requestTraceID(r)
	var req chatRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, traceID, http.StatusRequestEntityTooLarge, llm.ErrorInvalidRequest)
			return req, traceID, err
		}
		writeError(w, traceID, http.StatusBadRequest, llm.ErrorInvalidRequest)
		return req, traceID, err
	}
	if err := ensureEOF(decoder); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, traceID, http.StatusRequestEntityTooLarge, llm.ErrorInvalidRequest)
			return req, traceID, err
		}
		writeError(w, traceID, http.StatusBadRequest, llm.ErrorInvalidRequest)
		return req, traceID, err
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		err := errors.New("message is required")
		writeError(w, traceID, http.StatusBadRequest, llm.ErrorInvalidRequest)
		return req, traceID, err
	}
	if len(req.SessionID) > 128 {
		err := errors.New("session_id is too long")
		writeError(w, traceID, http.StatusBadRequest, llm.ErrorInvalidRequest)
		return req, traceID, err
	}
	if req.SessionID == "" {
		req.SessionID, _ = session.NewID()
	}
	return req, traceID, nil
}

func (h *Handler) requestMessages(req chatRequest) []llm.Message {
	messages := h.sessions.Messages(req.SessionID)
	return append(messages, llm.Message{Role: llm.RoleUser, Content: req.Message})
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, started time.Time, traceID string, err error) {
	kind := llm.KindOf(err)
	status := statusForError(kind)
	h.logger.Log(r.Context(), metrics.Event{TraceID: traceID, Operation: "chat", Duration: time.Since(started), ErrorKind: kind, StatusCode: status})
	writeError(w, traceID, status, kind)
}

func statusForError(kind llm.ErrorKind) int {
	switch kind {
	case llm.ErrorInvalidRequest:
		return http.StatusBadRequest
	case llm.ErrorAuthentication:
		return http.StatusUnauthorized
	case llm.ErrorRateLimit:
		return http.StatusTooManyRequests
	case llm.ErrorTimeout, llm.ErrorCanceled:
		return http.StatusGatewayTimeout
	case llm.ErrorResponseTooLarge:
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusBadGateway
	}
}

func ensureEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("request must contain one JSON object")
}

func writeError(w http.ResponseWriter, traceID string, status int, kind llm.ErrorKind) {
	writeJSON(w, status, map[string]any{
		"error":    map[string]string{"kind": string(kind), "message": http.StatusText(status)},
		"trace_id": traceID,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
