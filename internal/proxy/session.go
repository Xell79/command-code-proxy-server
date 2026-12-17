package proxy

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

const (
	sessionTTL  = time.Hour
	maxSessions = 1000
)

type sessionEntry struct {
	messages []api.OpenAIMessage
	owner    string
	bytes    int
	created  time.Time
}

// ResponseSessionStore holds completed /v1/responses conversations so
// subsequent requests can chain via previous_response_id.
//
// Entries are scoped to the caller that created them. The owner value is a
// non-reversible identifier; the raw credential is not stored. A lookup by
// another caller is indistinguishable from a missing id.
type ResponseSessionStore struct {
	mu         sync.Mutex
	entries    map[string]sessionEntry
	totalBytes int
}

func NewResponseSessionStore() *ResponseSessionStore {
	return &ResponseSessionStore{entries: make(map[string]sessionEntry)}
}

// Insert stores a copy of messages for owner. An empty id is ignored.
// A conversation at or above sessionByteBudget is not stored, and neither
// is one that cannot be measured. Eviction prefers expired entries, then
// the oldest, until both the count and the global byte ceiling hold.
func (s *ResponseSessionStore) Insert(id string, messages []api.OpenAIMessage, owner string) {
	if id == "" || owner == "" {
		return
	}
	n, ok := sessionSize(messages)
	if !ok || n >= sessionByteBudget {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if prev, exists := s.entries[id]; exists {
		s.totalBytes -= prev.bytes
		delete(s.entries, id)
	}
	s.evictLocked(now)
	copied := make([]api.OpenAIMessage, len(messages))
	copy(copied, messages)
	s.entries[id] = sessionEntry{messages: copied, owner: owner, bytes: n, created: now}
	s.totalBytes += n
	s.evictLocked(now)
}

// Get returns a copy of the conversation when id exists, has not expired,
// and owner matches. found is false for a missing, expired, or cross-caller
// id. Callers must not distinguish those cases in a client-facing message.
func (s *ResponseSessionStore) Get(id, owner string) ([]api.OpenAIMessage, bool) {
	if id == "" || owner == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok || entry.owner != owner {
		return nil, false
	}
	if time.Since(entry.created) >= sessionTTL {
		s.totalBytes -= entry.bytes
		delete(s.entries, id)
		return nil, false
	}
	copied := make([]api.OpenAIMessage, len(entry.messages))
	copy(copied, entry.messages)
	return copied, true
}

func (s *ResponseSessionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *ResponseSessionStore) TotalBytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalBytes
}

func (s *ResponseSessionStore) evictLocked(now time.Time) {
	for id, e := range s.entries {
		if now.Sub(e.created) >= sessionTTL {
			s.totalBytes -= e.bytes
			delete(s.entries, id)
		}
	}
	for len(s.entries) >= maxSessions || s.totalBytes >= maxSessionBytes {
		oldestID := ""
		oldestTime := now
		for id, e := range s.entries {
			if oldestID == "" || e.created.Before(oldestTime) {
				oldestID = id
				oldestTime = e.created
			}
		}
		if oldestID == "" {
			break
		}
		s.totalBytes -= s.entries[oldestID].bytes
		delete(s.entries, oldestID)
	}
}

// sessionSize is the retained JSON size, which includes text, image URLs,
// and tool-call arguments. A value that cannot be encoded is rejected so
// an unmeasured payload is never kept.
func sessionSize(messages []api.OpenAIMessage) (int, bool) {
	encoded, err := json.Marshal(messages)
	if err != nil {
		return 0, false
	}
	return len(encoded), true
}
