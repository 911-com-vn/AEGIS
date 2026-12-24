package automation

import "sync"

// F17-Δ7 #25: Per-automation lane serialization so two triggers of the same
// rule never race each other (adapted from Orca `automation-due-runs.ts`).

type LaneLocker struct {
	mu    sync.Mutex
	lanes map[string]*sync.Mutex
}

func NewLaneLocker() *LaneLocker {
	return &LaneLocker{lanes: map[string]*sync.Mutex{}}
}

func (l *LaneLocker) InLane(automationID string, fn func()) {
	l.mu.Lock()
	m, ok := l.lanes[automationID]
	if !ok {
		m = &sync.Mutex{}
		l.lanes[automationID] = m
	}
	l.mu.Unlock()

	m.Lock()
	defer m.Unlock()
	fn()
}
