package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/store"
	"go-ai-agent/internal/tools"
)

type HTTPConfig struct {
	Service           *Service
	Registry          *tools.Registry
	APIKeys           map[string]identity.Identity
	Async             bool
	PollInterval      time.Duration
	StreamTimeout     time.Duration
	HeartbeatInterval time.Duration
}

func NewHTTPHandler(config HTTPConfig) (http.Handler, error) {
	if config.Service == nil || config.Registry == nil || len(config.APIKeys) == 0 {
		return nil, store.ErrInvalid
	}
	if config.PollInterval <= 0 {
		config.PollInterval = 50 * time.Millisecond
	}
	if config.StreamTimeout <= 0 {
		config.StreamTimeout = 5 * time.Minute
	}
	if config.HeartbeatInterval <= 0 {
		config.HeartbeatInterval = 15 * time.Second
	}
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	router.GET("/readyz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ready"}) })
	api := &httpAPI{config: config}
	router.POST("/api/runs", api.createRun)
	router.GET("/api/runs/:id", api.getRun)
	router.GET("/api/runs/:id/events", api.events)
	router.POST("/api/approvals/:id/decision", api.decideApproval)
	router.GET("/api/tools", api.tools)
	protected := identity.APIKeyMiddleware(config.APIKeys, router)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			protected.ServeHTTP(w, r)
			return
		}
		router.ServeHTTP(w, r)
	})
	return observability.HTTPMiddleware(handler), nil
}

type httpAPI struct{ config HTTPConfig }

type createRunRequest struct {
	Kind  store.RunKind   `json:"kind"`
	Input json.RawMessage `json:"input"`
}

func (a *httpAPI) createRun(c *gin.Context) {
	var request createRunRequest
	if err := decodeRequest(c, &request); err != nil {
		writeAPIError(c, err)
		return
	}
	actor, _ := identity.FromContext(c.Request.Context())
	run, approval, err := a.config.Service.CreateRun(c.Request.Context(), actor, request.Kind, request.Input, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAPIError(c, err)
		return
	}
	if run.Kind != store.KindSimulatedChange {
		if a.config.Async {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 30*time.Second)
			go func() {
				defer cancel()
				_ = a.config.Service.ExecuteRun(ctx, actor, run.ID)
			}()
		} else {
			_ = a.config.Service.ExecuteRun(c.Request.Context(), actor, run.ID)
			updated, err := a.config.Service.Repository.GetRun(c.Request.Context(), actor.TenantID, run.ID)
			if err != nil {
				writeAPIError(c, err)
				return
			}
			run = updated
		}
	}
	response := gin.H{"run_id": run.ID, "status": run.Status}
	if approval != nil {
		response["approval_id"] = approval.ID
	}
	c.JSON(http.StatusAccepted, response)
}

func (a *httpAPI) getRun(c *gin.Context) {
	actor, _ := identity.FromContext(c.Request.Context())
	run, err := a.config.Service.GetRun(c.Request.Context(), actor, c.Param("id"))
	if err != nil {
		writeAPIError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}

func (a *httpAPI) decideApproval(c *gin.Context) {
	var request struct {
		Approved        bool  `json:"approved"`
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := decodeRequest(c, &request); err != nil {
		writeAPIError(c, err)
		return
	}
	actor, _ := identity.FromContext(c.Request.Context())
	approval, err := a.config.Service.Repository.GetApproval(c.Request.Context(), actor.TenantID, c.Param("id"))
	if err != nil {
		writeAPIError(c, err)
		return
	}
	if approval.ExpectedVersion != request.ExpectedVersion {
		writeAPIError(c, store.ErrConflict)
		return
	}
	approval, err = a.config.Service.DecideApproval(c.Request.Context(), actor, approval.ID, request.Approved)
	if err != nil {
		writeAPIError(c, err)
		return
	}
	c.JSON(http.StatusOK, approval)
}

func (a *httpAPI) tools(c *gin.Context) {
	actor, _ := identity.FromContext(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"tools": a.config.Registry.Catalog(actor)})
}

func decodeRequest(c *gin.Context, output any) error {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 70<<10)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		var maxBytes *http.MaxBytesError
		if errors.As(err, &maxBytes) {
			return maxBytes
		}
		return store.ErrInvalid
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return store.ErrInvalid
	}
	return nil
}

func writeAPIError(c *gin.Context, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		status, code = http.StatusUnauthorized, "unauthenticated"
	case errors.Is(err, identity.ErrPermissionDenied):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, store.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, store.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, store.ErrApprovalExpired):
		status, code = http.StatusConflict, "approval_expired"
	case errors.Is(err, store.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid_request"
	default:
		var maxBytes *http.MaxBytesError
		if errors.As(err, &maxBytes) {
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		}
	}
	if code == "internal" && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		status, code = http.StatusGatewayTimeout, "timeout"
	}
	c.JSON(status, gin.H{"error": code})
}
