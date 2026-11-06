package session_test

import (
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/session"
)

func TestMemoryStoresIndependentHistory(t *testing.T) {
	store := session.NewMemory()
	store.Append("one", llm.Message{Role: llm.RoleUser, Content: "first"})
	store.Append("two", llm.Message{Role: llm.RoleUser, Content: "second"})
	messages := store.Messages("one")
	messages[0].Content = "changed"
	if store.Messages("one")[0].Content != "first" {
		t.Fatal("returned history aliases stored data")
	}
	if len(store.Messages("two")) != 1 || store.Messages("two")[0].Content != "second" {
		t.Fatal("sessions share history")
	}
}

func TestNewID(t *testing.T) {
	one, err := session.NewID()
	if err != nil {
		t.Fatal(err)
	}
	two, _ := session.NewID()
	if len(one) != 32 || one == two {
		t.Fatalf("invalid IDs: %q, %q", one, two)
	}
}
