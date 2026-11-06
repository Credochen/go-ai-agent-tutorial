package rag_test

import (
	"testing"

	"go-ai-agent/internal/rag"
)

func TestPreferenceMemoryIsolationAndDeletion(t *testing.T) {
	memory := rag.NewPreferenceMemory()
	preference := rag.Preference{TenantID: "a", Subject: "alice", Key: "language", Value: "zh", Source: "explicit-setting"}
	if err := memory.Put(preference); err != nil {
		t.Fatal(err)
	}
	if _, ok := memory.Get("a", "bob", "language"); ok {
		t.Fatal("preference leaked to another subject")
	}
	if got, ok := memory.Get("a", "alice", "language"); !ok || got.Value != "zh" {
		t.Fatalf("preference = %+v", got)
	}
	memory.Delete("a", "alice", "language")
	if _, ok := memory.Get("a", "alice", "language"); ok {
		t.Fatal("preference was not deleted")
	}
}
