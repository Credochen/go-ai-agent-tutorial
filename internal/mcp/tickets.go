package mcp

import (
	"fmt"
	"strings"

	"go-ai-agent/internal/identity"
)

type Ticket struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Status   string   `json:"status"`
	Priority string   `json:"priority"`
	TenantID string   `json:"tenant_id"`
	Details  string   `json:"details"`
	Timeline []string `json:"timeline"`
}

var tickets = map[string]Ticket{
	"TCK-1001": {ID: "TCK-1001", Title: "网关超时", Status: "open", Priority: "P1", TenantID: "tenant-a", Details: "upstream timeout 持续 10 分钟", Timeline: []string{"09:00 告警创建", "09:03 值班人员确认"}},
	"TCK-1002": {ID: "TCK-1002", Title: "磁盘使用率", Status: "pending", Priority: "P2", TenantID: "tenant-a", Details: "/data 使用率 85%", Timeline: []string{"10:00 告警创建"}},
	"TCK-2001": {ID: "TCK-2001", Title: "其他租户秘密工单", Status: "open", Priority: "P1", TenantID: "tenant-b", Details: "tenant-b confidential", Timeline: []string{"11:00 告警创建"}},
}

func findTicket(actor identity.Identity, id string) (Ticket, error) {
	if err := validateActor(actor); err != nil {
		return Ticket{}, err
	}
	ticket, ok := tickets[id]
	if !ok || ticket.TenantID != actor.TenantID {
		return Ticket{}, fmt.Errorf("ticket %s not found", id)
	}
	return ticket, nil
}

func searchTickets(actor identity.Identity, query string) ([]Ticket, error) {
	if err := validateActor(actor); err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	var result []Ticket
	for _, id := range []string{"TCK-1001", "TCK-1002", "TCK-2001"} {
		ticket := tickets[id]
		if ticket.TenantID != actor.TenantID {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(ticket.Title+ticket.Details), query) {
			result = append(result, ticket)
		}
	}
	return result, nil
}

func validateActor(actor identity.Identity) error {
	if actor.Subject == "" || actor.TenantID == "" || !actor.Has("ticket:read") {
		return fmt.Errorf("ticket:read permission is required")
	}
	return nil
}
