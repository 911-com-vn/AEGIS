package automation

import "sync"

// F17-Δ7 #25: Per-automation lane serialization so two triggers of the same
// rule never race each other (adapted from Orca `automation-due-runs.ts`).
//
// Ref-counted entries are evicted as soon as the last waiter exits the lane,
// keeping memory strictly O(active lanes) instead of growing without bound
// across ephemeral/deleted automations.

type laneEntry struct {
	mu   sync.Mutex
	refs int
}

type LaneLocker struct {
	mu    sync.Mutex
	lanes map[string]*laneEntry
}

func NewLaneLocker() *LaneLocker {
	return &LaneLocker{lanes: map[string]*laneEntry{}}
}

func (l *LaneLocker) InLane(automationID string, fn func()) {
	l.mu.Lock()
	e, ok := l.lanes[automationID]
	if !ok {
		e = &laneEntry{}
		l.lanes[automationID] = e
	}
	e.refs++
	l.mu.Unlock()

	e.mu.Lock()
	defer func() {
		e.mu.Unlock()
		l.mu.Lock()
		e.refs--
		if e.refs == 0 && l.lanes[automationID] == e {
			delete(l.lanes, automationID)
		}
		l.mu.Unlock()
	}()
	fn()
}

// ActiveLanes returns the number of currently held/contended lane locks.
func (l *LaneLocker) ActiveLanes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lanes)
}
