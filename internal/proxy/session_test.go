package proxy

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestResponseSessionStoreInsertGet(t *testing.T) {
	s := NewResponseSessionStore()
	msgs := []api.OpenAIMessage{{Role: "user", Content: "hi"}}
	s.Insert("resp-1", msgs, "owner-a")
	got, ok := s.Get("resp-1", "owner-a")
	if !ok {
		t.Fatal("owner should find its session")
	}
	if len(got) != 1 || got[0].Role != "user" {
		t.Fatalf("unexpected get: %#v", got)
	}
	got[0].Role = "mutated"
	again, ok := s.Get("resp-1", "owner-a")
	if !ok {
		t.Fatal("owner should find its session again")
	}
	if again[0].Role != "user" {
		t.Fatal("store should return a copy")
	}
}

func TestResponseSessionStoreMissingAndEmpty(t *testing.T) {
	s := NewResponseSessionStore()
	if _, ok := s.Get("missing", "owner-a"); ok {
		t.Fatal("missing id should return not found")
	}
	s.Insert("", []api.OpenAIMessage{{Role: "user", Content: "x"}}, "owner-a")
	if s.Len() != 0 {
		t.Fatal("empty id should not be stored")
	}
}

func TestResponseSessionStoreExpiry(t *testing.T) {
	s := NewResponseSessionStore()
	s.Insert("old", []api.OpenAIMessage{{Role: "user", Content: "x"}}, "owner-a")
	s.mu.Lock()
	e := s.entries["old"]
	e.created = time.Now().Add(-sessionTTL - time.Second)
	s.entries["old"] = e
	s.mu.Unlock()
	if _, ok := s.Get("old", "owner-a"); ok {
		t.Fatal("expired session should return not found")
	}
}

func TestResponseSessionStoreCap(t *testing.T) {
	s := NewResponseSessionStore()
	for i := 0; i < maxSessions+5; i++ {
		s.Insert(fmt.Sprintf("id-%d", i), []api.OpenAIMessage{{Role: "user", Content: i}}, "owner-a")
	}
	if s.Len() > maxSessions {
		t.Fatalf("len = %d, want <= %d", s.Len(), maxSessions)
	}
}

func TestResponseSessionStoreOwnerIsolation(t *testing.T) {
	s := NewResponseSessionStore()
	s.Insert("resp-1", []api.OpenAIMessage{{Role: "user", Content: "secret"}}, "owner-a")
	if _, ok := s.Get("resp-1", "owner-b"); ok {
		t.Fatal("cross-caller lookup must look like a miss")
	}
	if _, ok := s.Get("resp-1", ""); ok {
		t.Fatal("empty owner must not read a session")
	}
	got, ok := s.Get("resp-1", "owner-a")
	if !ok || len(got) != 1 {
		t.Fatal("owner lookup must still succeed")
	}
	s.Insert("resp-1", []api.OpenAIMessage{{Role: "user", Content: "other"}}, "owner-b")
	_, ok = s.Get("resp-1", "owner-a")
	if ok {
		t.Fatal("replacement by another owner must not remain readable by the first")
	}
	got, ok = s.Get("resp-1", "owner-b")
	if !ok || got[0].Content != "other" {
		t.Fatalf("new owner lookup: %#v %v", got, ok)
	}
}

func TestResponseSessionStoreByteBounds(t *testing.T) {
	s := NewResponseSessionStore()
	image := map[string]any{
		"type":      "image_url",
		"image_url": map[string]any{"url": "data:image/png;base64," + strings.Repeat("A", sessionByteBudget)},
	}
	s.Insert("huge", []api.OpenAIMessage{{Role: "user", Content: []any{image}}}, "owner-a")
	if s.Len() != 0 {
		t.Fatal("entry at or above the per-entry budget must not be stored")
	}

	tool := api.ToolCall{ID: "call", Type: "function", Function: api.FunctionCall{
		Name:      "write",
		Arguments: strings.Repeat("x", sessionByteBudget),
	}}
	s.Insert("tool", []api.OpenAIMessage{{Role: "assistant", ToolCalls: []api.ToolCall{tool}}}, "owner-a")
	if s.Len() != 0 {
		t.Fatal("oversized tool arguments must count toward the entry budget")
	}

	payload := strings.Repeat("y", 64<<10)
	for i := 0; i < 200; i++ {
		s.Insert(fmt.Sprintf("id-%d", i), []api.OpenAIMessage{{Role: "user", Content: payload}}, "owner-a")
	}
	if s.TotalBytes() > maxSessionBytes {
		t.Fatalf("total bytes %d exceed %d", s.TotalBytes(), maxSessionBytes)
	}
	if s.Len() == 0 {
		t.Fatal("global budget should retain the newest fitting entries")
	}
}
