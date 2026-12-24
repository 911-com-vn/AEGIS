package cluster

import (
	"sync"
	"time"
)

// F17-Δ15 #158, #159, #160, #170: Push contract, egress mux descriptor,
// hosted start-retry backoff, and deferred search index queue.

// #158: Cross-platform push payload contract.
type PushNotification struct {
	Target   string `json:"target"` // mobile | desktop | web
	Title    string `json:"title"`
	Body     string `json:"body"`
	DeepLink string `json:"deep_link,omitempty"`
}

// #159: Multiplexed egress channel descriptor.
type EgressMuxChannel struct {
	ChannelID string `json:"channel_id"`
	RunID     string `json:"run_id"`
	Target    string `json:"target"`
}

// #160: Bounded exponential start-retry delay.
func HostedStartRetryDelay(attempt int, base, max time.Duration) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := base << uint(attempt)
	if d <= 0 || d > max {
		return max
	}
	return d
}

// #170: Non-blocking deferred search indexing queue.
type DeferredIndexQueue struct {
	mu    sync.Mutex
	items []string
}

func NewDeferredIndexQueue() *DeferredIndexQueue { return &DeferredIndexQueue{} }
func (q *DeferredIndexQueue) Enqueue(docID string) {
	q.mu.Lock()
	q.items = append(q.items, docID)
	q.mu.Unlock()
}
func (q *DeferredIndexQueue) Drain() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.items
	q.items = nil
	return out
}
