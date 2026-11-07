package tools

import (
	"encoding/json"
	"sort"

	"go-ai-agent/internal/identity"
)

type CatalogEntry struct {
	Name               string          `json:"name"`
	Description        string          `json:"description"`
	Schema             json.RawMessage `json:"schema"`
	ReadOnly           bool            `json:"read_only"`
	RequiredPermission string          `json:"required_permission"`
}

func (r *Registry) Catalog(actor identity.Identity) []CatalogEntry {
	names := make([]string, 0, len(r.tools))
	for name, entry := range r.tools {
		if actor.Has(entry.permission) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	catalog := make([]CatalogEntry, 0, len(names))
	for _, name := range names {
		entry := r.tools[name]
		catalog = append(catalog, CatalogEntry{
			Name: name, Description: entry.tool.Description(),
			Schema:   append(json.RawMessage(nil), entry.tool.Schema()...),
			ReadOnly: entry.tool.ReadOnly(), RequiredPermission: entry.permission,
		})
	}
	return catalog
}
