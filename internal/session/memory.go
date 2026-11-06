package session

import (
	"crypto/rand"
	"encoding/hex"
	"sync"

	"go-ai-agent/internal/llm"
)

type Memory struct {
	mu       sync.RWMutex
	sessions map[string][]llm.Message
}

func NewMemory() *Memory {
	return &Memory{sessions: make(map[string][]llm.Message)}
}

func (m *Memory) Messages(id string) []llm.Message {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneMessages(m.sessions[id])
}

func (m *Memory) Append(id string, messages ...llm.Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[id] = append(m.sessions[id], cloneMessages(messages)...)
}

func NewID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func cloneMessages(messages []llm.Message) []llm.Message {
	cloned := make([]llm.Message, len(messages))
	for i, message := range messages {
		cloned[i] = message
		cloned[i].ToolCalls = append([]llm.ToolCall(nil), message.ToolCalls...)
	}
	return cloned
}
