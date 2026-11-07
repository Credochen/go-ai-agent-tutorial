package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/store"
)

// events streams persisted run events over SSE. The `id:` field carries the
// persisted sequence number so clients can resume via Last-Event-ID or
// ?after=. While idle the handler emits heartbeat comments so proxies and
// clients can distinguish a live stream from a dead connection.
func (a *httpAPI) events(c *gin.Context) {
	actor, _ := identity.FromContext(c.Request.Context())
	runID := c.Param("id")
	run, err := a.config.Service.GetRun(c.Request.Context(), actor, runID)
	if err != nil {
		writeAPIError(c, err)
		return
	}
	after, err := eventCursor(c)
	if err != nil {
		writeAPIError(c, store.ErrInvalid)
		return
	}
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Now().Add(a.config.StreamTimeout))
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.Flush()
	lastWrite := time.Now()
	for {
		events, err := a.config.Service.Repository.ListEvents(c.Request.Context(), actor.TenantID, runID, after, 100)
		if err != nil {
			return
		}
		for _, event := range events {
			data := event.Data
			if len(data) == 0 {
				data = json.RawMessage("null")
			}
			if _, err := fmt.Fprintf(c.Writer, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Type, data); err != nil {
				return
			}
			after = event.Sequence
		}
		if len(events) > 0 {
			lastWrite = time.Now()
			c.Writer.Flush()
		} else if time.Since(lastWrite) >= a.config.HeartbeatInterval {
			if _, err := fmt.Fprintf(c.Writer, ": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
			lastWrite = time.Now()
		}
		if terminal(run.Status) && len(events) < 100 {
			return
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-time.After(a.config.PollInterval):
		}
		run, err = a.config.Service.GetRun(c.Request.Context(), actor, runID)
		if err != nil {
			return
		}
	}
}

func eventCursor(c *gin.Context) (int64, error) {
	value := c.GetHeader("Last-Event-ID")
	if value == "" {
		value = c.Query("after")
	}
	if value == "" {
		return 0, nil
	}
	cursor, err := strconv.ParseInt(value, 10, 64)
	if err != nil || cursor < 0 {
		return 0, store.ErrInvalid
	}
	return cursor, nil
}
