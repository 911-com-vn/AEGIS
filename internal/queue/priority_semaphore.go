package queue

import (
	"context"
	"sync"
)

// F17-Δ18 #254: PrioritySemaphore prioritizes control-lane operations
// (cancel/approval/health) ahead of background bulk work (Orca pattern).
type PrioritySemaphore struct {
	mu          sync.Mutex
	inUse       int
	capacity    int
	highWaiters []chan struct{}
	lowWaiters  []chan struct{}
}

func NewPrioritySemaphore(capacity int) *PrioritySemaphore {
	if capacity <= 0 {
		capacity = 1
	}
	return &PrioritySemaphore{capacity: capacity}
}

func (s *PrioritySemaphore) Acquire(ctx context.Context, highPriority bool) error {
	s.mu.Lock()
	if s.inUse < s.capacity && (highPriority || len(s.highWaiters) == 0) {
		s.inUse++
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	if highPriority {
		s.highWaiters = append(s.highWaiters, ch)
	} else {
		s.lowWaiters = append(s.lowWaiters, ch)
	}
	s.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		s.removeWaiter(ch, highPriority)
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *PrioritySemaphore) Release() {
	s.mu.Lock()
	if len(s.highWaiters) > 0 {
		ch := s.highWaiters[0]
		s.highWaiters = s.highWaiters[1:]
		s.mu.Unlock()
		close(ch)
		return
	}
	if len(s.lowWaiters) > 0 {
		ch := s.lowWaiters[0]
		s.lowWaiters = s.lowWaiters[1:]
		s.mu.Unlock()
		close(ch)
		return
	}
	if s.inUse > 0 {
		s.inUse--
	}
	s.mu.Unlock()
}

func (s *PrioritySemaphore) removeWaiter(target chan struct{}, high bool) {
	list := s.lowWaiters
	if high {
		list = s.highWaiters
	}
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if high {
		s.highWaiters = list
	} else {
		s.lowWaiters = list
	}
}
