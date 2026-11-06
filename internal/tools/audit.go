package tools

import (
	"context"
	"sync"
)

type MemoryAuditor struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (a *MemoryAuditor) Record(_ context.Context, event AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, event)
}

func (a *MemoryAuditor) Events() []AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AuditEvent(nil), a.events...)
}
