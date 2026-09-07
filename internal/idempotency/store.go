// Package idempotency provides (workspace_id, key) -> run_id mapping with TTL.
package idempotency

import (
	"sync"
	"time"
)

// entry is one stored key.
type entry struct {
	runID     string
	expiresAt time.Time
}

// InMemoryStore is a thread-safe in-memory idempotency store.
// Production wiring (F3) will swap for a Redis-backed implementation.
type InMemoryStore struct {
	mu      sync.RWMutex
	entries map[string]entry
	ttl     time.Duration
}

// NewInMemoryStore creates a store with the given TTL.
func NewInMemoryStore(ttl time.Duration) *InMemoryStore {
	return &InMemoryStore{
		entries: map[string]entry{},
		ttl:     ttl,
	}
}

func key(ws, idempotencyKey string) string {
	return ws + "|" + idempotencyKey
}

// Put records (ws, key) -> runID. If already present (and not expired),
// returns the existing runID.
func (s *InMemoryStore) Put(ws, idempotencyKey, runID string) (string, error) {
	k := key(ws, idempotencyKey)
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.entries[k]; ok && now.Before(e.expiresAt) {
		return e.runID, nil // idempotent return
	}
	s.entries[k] = entry{runID: runID, expiresAt: now.Add(s.ttl)}
	return runID, nil
}

// Get returns the runID for (ws, key) if present and not expired.
func (s *InMemoryStore) Get(ws, idempotencyKey string) (string, bool) {
	k := key(ws, idempotencyKey)
	now := time.Now()

	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[k]
	if !ok {
		return "", false
	}
	if !now.Before(e.expiresAt) {
		return "", false
	}
	return e.runID, true
}

// GC removes expired entries. Call periodically.
func (s *InMemoryStore) GC() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	removed := 0
	for k, e := range s.entries {
		if !now.Before(e.expiresAt) {
			delete(s.entries, k)
			removed++
		}
	}
	return removed
}
