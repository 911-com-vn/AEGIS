package cluster

import "sync"

// RunStateStore tracks the terminal/current status of each run
// (QUEUED, RUNNING, COMPLETED, FAILED, ABORTED). In-memory for now;
// a Postgres-backed store is F5.1+. Written by the NATS consumer on
// run.completed/run.failed events, read by GET /runs/:id.
type RunStateStore struct {
	mu     sync.RWMutex
	states map[string]string
}

func NewRunStateStore() *RunStateStore {
	return &RunStateStore{states: map[string]string{}}
}

// Set records a run's status.
func (s *RunStateStore) Set(runID, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[runID] = status
}

// Get returns the run's status and whether it is known.
func (s *RunStateStore) Get(runID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	status, ok := s.states[runID]
	return status, ok
}
