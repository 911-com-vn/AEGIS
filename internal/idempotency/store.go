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

// InMemoryStore is a thread-safe in-memory idempotency store, for one gateway
// without a database. PostgresRunKeys is the shared one.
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
//
// Deprecated for request handling: a separate Get + Put leaves a TOCTOU window
// in which concurrent callers all miss the check and all proceed. Use Reserve,
// which fuses the check and the write into one critical section.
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

// Reserve atomically claims (ws, key) for runID and reports whether THIS caller
// won the claim. It is the single-operation form of Get+Put: with N concurrent
// callers carrying the same key, exactly one receives created == true and the
// rest receive the winning runID with created == false.
//
// This exists because the previous Get-then-Put pair let every concurrent
// caller miss the check and dispatch its own run (see
// internal/router/idempotency_race_test.go).
func (s *InMemoryStore) Reserve(ws, idempotencyKey, runID string) (existing string, created bool) {
	k := key(ws, idempotencyKey)
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.entries[k]; ok && now.Before(e.expiresAt) {
		return e.runID, false
	}
	s.entries[k] = entry{runID: runID, expiresAt: now.Add(s.ttl)}
	return runID, true
}

// Keep does nothing: a claim lasts from the start.
func (s *InMemoryStore) Keep(_, _, _ string) {}

// Release drops the claim runID holds on (ws, key), so a request that failed
// after Reserve can be retried with the same key. A claim held by another run
// is left alone.
func (s *InMemoryStore) Release(ws, idempotencyKey, runID string) {
	k := key(ws, idempotencyKey)
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[k]; ok && e.runID == runID {
		delete(s.entries, k)
	}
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
