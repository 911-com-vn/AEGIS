package router

import (
	"sync"
	"time"
)

// F17-Δ19 #287: Slow RPC trace threshold logger record.
type SlowRPCRecord struct {
	Op       string
	Duration time.Duration
	At       time.Time
}

func IsSlowRPC(d, threshold time.Duration) bool {
	if threshold <= 0 {
		threshold = 500 * time.Millisecond
	}
	return d >= threshold
}

// F17-Δ19 #289: Bounded ring buffer for recent tunnel/relay frame history.
type RelayHistoryRing struct {
	mu    sync.Mutex
	items []string
	max   int
}

func NewRelayHistoryRing(max int) *RelayHistoryRing {
	if max <= 0 {
		max = 64
	}
	return &RelayHistoryRing{max: max}
}

func (r *RelayHistoryRing) Add(entry string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, entry)
	if len(r.items) > r.max {
		r.items = r.items[len(r.items)-r.max:]
	}
}

func (r *RelayHistoryRing) Snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.items))
	copy(out, r.items)
	return out
}
