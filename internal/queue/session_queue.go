package queue

import (
	"errors"
	"strings"
	"sync"
)

var (
	// ErrSessionBusy indicates another run for the same session_id is currently active.
	ErrSessionBusy = errors.New("session_busy")
	// ErrRunAlreadyStarted indicates a queued run already began dispatching and can no longer be edited.
	ErrRunAlreadyStarted = errors.New("run_already_started")
	// ErrPendingRunNotFound indicates no queued prompt record exists for the run.
	ErrPendingRunNotFound = errors.New("pending_run_not_found")
)

// SessionSerializer ensures at most one run executes per session_id at a time (AG-16).
// Queued runs hitting a busy session return errWaiting and do NOT burn attempt budget.
type SessionSerializer struct {
	mu     sync.Mutex
	active map[string]string // session_id -> active run_id
}

// NewSessionSerializer creates an empty SessionSerializer.
func NewSessionSerializer() *SessionSerializer {
	return &SessionSerializer{active: map[string]string{}}
}

// TryAcquire claims sessionID for runID. Idempotent if runID already holds it.
func (s *SessionSerializer) TryAcquire(sessionID, runID string) bool {
	sid := strings.TrimSpace(sessionID)
	rid := strings.TrimSpace(runID)
	if sid == "" || rid == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, busy := s.active[sid]; busy && cur != rid {
		return false
	}
	s.active[sid] = rid
	return true
}

// Release frees sessionID if held by runID (or unconditionally if runID == "").
func (s *SessionSerializer) Release(sessionID, runID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.active[sid]; ok && (runID == "" || cur == runID) {
		delete(s.active, sid)
	}
}

// ReleaseRun frees any session slot currently held by runID.
func (s *SessionSerializer) ReleaseRun(runID string) {
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for sid, cur := range s.active {
		if cur == rid {
			delete(s.active, sid)
		}
	}
}

// ActiveRun returns the run_id currently holding sessionID, or "".
func (s *SessionSerializer) ActiveRun(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[strings.TrimSpace(sessionID)]
}

// PendingPromptStore provides race-free atomic editing of a queued run's prompt
// before dispatch starts (AG-16). Either Edit wins (and dispatch sees the new
// prompt) or ClaimForDispatch wins (and Edit gets ErrRunAlreadyStarted).
type PendingPromptStore struct {
	mu      sync.Mutex
	entries map[string]*pendingPromptEntry
}

type pendingPromptEntry struct {
	workspaceID string
	prompt      string
	claimed     bool
}

// NewPendingPromptStore constructs a PendingPromptStore.
func NewPendingPromptStore() *PendingPromptStore {
	return &PendingPromptStore{entries: map[string]*pendingPromptEntry{}}
}

// Register records a newly queued run's initial prompt.
func (p *PendingPromptStore) Register(runID, workspaceID, prompt string) {
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entries[rid] = &pendingPromptEntry{
		workspaceID: workspaceID,
		prompt:      prompt,
	}
}

// Edit atomically replaces the prompt of a queued run if dispatch has not started.
func (p *PendingPromptStore) Edit(runID, workspaceID, newPrompt string) (oldPrompt string, err error) {
	rid := strings.TrimSpace(runID)
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[rid]
	if !ok || (workspaceID != "" && e.workspaceID != workspaceID) {
		return "", ErrPendingRunNotFound
	}
	if e.claimed {
		return "", ErrRunAlreadyStarted
	}
	old := e.prompt
	e.prompt = newPrompt
	return old, nil
}

// ClaimForDispatch atomically locks the run as started and returns the effective
// prompt (edited prompt if registered, otherwise fallback).
func (p *PendingPromptStore) ClaimForDispatch(runID, fallback string) string {
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return fallback
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[rid]
	if !ok {
		p.entries[rid] = &pendingPromptEntry{prompt: fallback, claimed: true}
		return fallback
	}
	e.claimed = true
	return e.prompt
}

// Forget removes a terminal run entry to keep memory bounded.
func (p *PendingPromptStore) Forget(runID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.entries, strings.TrimSpace(runID))
}
