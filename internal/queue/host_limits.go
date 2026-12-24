package queue

import "sync"

// F17-Δ7 #16: Host-level global agent limit & concurrent turn limits
// (adapted from OpenBot host-agent-limit / host-turn-limits preference stores).

type HostLimits struct {
	mu               sync.RWMutex
	maxAgents        int
	maxActiveTurns   int
	currentAgents    int
	currentTurns     int
}

func NewHostLimits(maxAgents, maxActiveTurns int) *HostLimits {
	if maxAgents <= 0 {
		maxAgents = 64
	}
	if maxActiveTurns <= 0 {
		maxActiveTurns = 16
	}
	return &HostLimits{maxAgents: maxAgents, maxActiveTurns: maxActiveTurns}
}

func (h *HostLimits) TryAcquireTurn() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.currentTurns >= h.maxActiveTurns {
		return false
	}
	h.currentTurns++
	return true
}

func (h *HostLimits) ReleaseTurn() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.currentTurns > 0 {
		h.currentTurns--
	}
}

func (h *HostLimits) CanRegisterAgent(activeAgents int) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return activeAgents < h.maxAgents
}
