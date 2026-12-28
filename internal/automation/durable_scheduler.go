package automation

import (
	"sort"
	"sync"
	"time"
)

// DurableDeadline represents a persisted future wake point for a routine,
// monitor, or retry continuation (#6 Durable Continuation Scheduler).
type DurableDeadline struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"` // routine | monitor | retry
	TargetID    string     `json:"target_id"`
	WorkspaceID string     `json:"workspace_id"`
	FireAt      time.Time  `json:"fire_at"`
	ClaimedBy   string     `json:"claimed_by,omitempty"`
	ClaimedAt   *time.Time `json:"claimed_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// DurableDeadlineScheduler schedules exact future deadlines with atomic claim
// semantics and immediate wake notifications on schedule mutations.
type DurableDeadlineScheduler struct {
	mu      sync.Mutex
	items   map[string]DurableDeadline
	changed chan struct{}
}

func NewDurableDeadlineScheduler() *DurableDeadlineScheduler {
	return &DurableDeadlineScheduler{
		items:   map[string]DurableDeadline{},
		changed: make(chan struct{}, 1),
	}
}

func (s *DurableDeadlineScheduler) Upsert(d DurableDeadline) {
	s.mu.Lock()
	s.items[d.ID] = d
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *DurableDeadlineScheduler) NotifyChan() <-chan struct{} {
	return s.changed
}

// NextDeadline returns the earliest unclaimed, uncompleted deadline.
func (s *DurableDeadlineScheduler) NextDeadline() (DurableDeadline, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best DurableDeadline
	found := false
	for _, d := range s.items {
		if d.CompletedAt != nil || d.ClaimedBy != "" {
			continue
		}
		if !found || d.FireAt.Before(best.FireAt) {
			best = d
			found = true
		}
	}
	return best, found
}

// ClaimDue atomically claims up to limit deadlines whose fire_at <= now.
func (s *DurableDeadlineScheduler) ClaimDue(now time.Time, workerID string, limit int) []DurableDeadline {
	if limit <= 0 {
		limit = 25
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []DurableDeadline
	for _, d := range s.items {
		if d.CompletedAt != nil || d.ClaimedBy != "" {
			continue
		}
		if !d.FireAt.After(now) {
			due = append(due, d)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].FireAt.Before(due[j].FireAt) })
	if len(due) > limit {
		due = due[:limit]
	}
	claimedAt := now.UTC()
	for i := range due {
		due[i].ClaimedBy = workerID
		due[i].ClaimedAt = &claimedAt
		s.items[due[i].ID] = due[i]
	}
	return due
}

func (s *DurableDeadlineScheduler) Complete(id string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.items[id]; ok {
		t := now.UTC()
		d.CompletedAt = &t
		s.items[id] = d
	}
}
