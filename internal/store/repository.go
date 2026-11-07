package store

import (
	"context"
	"time"
)

// Repository applies tenant scoping and durable run/event consistency at every boundary.
type Repository interface {
	CreateRun(context.Context, *Run, *Approval) (bool, error)
	GetRun(context.Context, string, string) (Run, error)
	ListActive(context.Context, int, int) ([]Run, error)
	SaveRun(context.Context, *Run, uint64, Event) (Event, error)
	ListEvents(context.Context, string, string, int64, int) ([]Event, error)
	GetApproval(context.Context, string, string) (Approval, error)
	DecideApproval(context.Context, string, string, bool, string, time.Time) (Approval, bool, error)
}
