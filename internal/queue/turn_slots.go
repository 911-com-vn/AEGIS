package queue

import "time"

// TurnCandidate represents the head item waiting in a concurrency lane
// (F17-Δ4 #5, adapted from openbot-hub/openbot `src/backend/agent/turn-slots.ts`).
type TurnCandidate struct {
	Lane      string
	IsHuman   bool
	CreatedAt time.Time
}

// TurnSlots enforces a global concurrency cap while always letting human-
// initiated turns start ahead of automated/agent turns (FIFO within each tier).
type TurnSlots struct {
	Limit     int
	IsRunning func(lane string) bool
	IsWaiting func(lane string) bool
	Head      func(lane string) (TurnCandidate, bool)
	Lanes     func() []string
}

func startsBefore(a, b TurnCandidate) bool {
	if a.IsHuman != b.IsHuman {
		return a.IsHuman
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.Lane < b.Lane
}

// MayStart reports whether `lane` may acquire a free slot right now.
func (s *TurnSlots) MayStart(lane string) bool {
	if s == nil || s.Limit <= 0 {
		return true
	}
	lanes := s.Lanes()
	running := 0
	for _, id := range lanes {
		if s.IsRunning != nil && s.IsRunning(id) {
			running++
		}
	}
	free := s.Limit - running
	if free <= 0 {
		return false
	}
	if s.Head == nil {
		return true
	}
	head, ok := s.Head(lane)
	if !ok {
		return true
	}
	ahead := 0
	for _, other := range lanes {
		if other == lane {
			continue
		}
		if s.IsRunning != nil && s.IsRunning(other) {
			continue
		}
		if s.IsWaiting != nil && !s.IsWaiting(other) {
			continue
		}
		otherHead, ok := s.Head(other)
		if ok && startsBefore(otherHead, head) {
			ahead++
		}
	}
	return ahead < free
}
