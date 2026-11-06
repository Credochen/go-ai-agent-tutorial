package rag

import (
	"fmt"
	"sync"
)

type Preference struct {
	TenantID string
	Subject  string
	Key      string
	Value    string
	Source   string
}

type PreferenceMemory struct {
	mu      sync.RWMutex
	entries map[string]Preference
}

func NewPreferenceMemory() *PreferenceMemory {
	return &PreferenceMemory{entries: make(map[string]Preference)}
}

func preferenceKey(tenantID, subject, key string) string {
	return tenantID + ":" + subject + ":" + key
}

func (m *PreferenceMemory) Put(preference Preference) error {
	if preference.TenantID == "" || preference.Subject == "" || preference.Key == "" || preference.Source == "" {
		return fmt.Errorf("tenant, subject, key and source are required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[preferenceKey(preference.TenantID, preference.Subject, preference.Key)] = preference
	return nil
}

func (m *PreferenceMemory) Get(tenantID, subject, key string) (Preference, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	preference, ok := m.entries[preferenceKey(tenantID, subject, key)]
	return preference, ok
}

func (m *PreferenceMemory) Delete(tenantID, subject, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, preferenceKey(tenantID, subject, key))
}

type WorkingMemory struct {
	Task       string
	Facts      map[string]string
	Evidence   []Citation
	NextAction string
}

type MemoryLayers struct {
	Conversation []string
	Working      WorkingMemory
	Preferences  []Preference
	External     []Chunk
}
