package approval

import (
	"sort"
	"sync"
	"time"
)

// F17-Δ5 #7: Persistent open approval card state across browser reconnects
// and gateway restarts.
type ApprovalCard struct {
	ApprovalID string    `json:"approval_id"`
	RunID      string    `json:"run_id"`
	Action     string    `json:"action"`
	Summary    string    `json:"summary"`
	State      string    `json:"state"` // open | resolved | expired
	UpdatedAt  time.Time `json:"updated_at"`
}

type CardStateStore struct {
	mu    sync.RWMutex
	cards map[string]ApprovalCard
}

func NewCardStateStore() *CardStateStore {
	return &CardStateStore{cards: map[string]ApprovalCard{}}
}

func (s *CardStateStore) Open(card ApprovalCard, now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	card.State = "open"
	card.UpdatedAt = now
	s.mu.Lock()
	s.cards[card.ApprovalID] = card
	s.mu.Unlock()
}

func (s *CardStateStore) Resolve(approvalID, state string, now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cards[approvalID]
	if !ok {
		return false
	}
	if state == "" {
		state = "resolved"
	}
	c.State = state
	c.UpdatedAt = now
	s.cards[approvalID] = c
	return true
}

func (s *CardStateStore) ListOpen(runID string) []ApprovalCard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ApprovalCard
	for _, c := range s.cards {
		if c.State != "open" {
			continue
		}
		if runID != "" && c.RunID != runID {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.Before(out[j].UpdatedAt) })
	return out
}
