// Package automation - F13 (spec 2026-09-15): trigger-driven dispatch.
// v1 slice: interval triggers + in-memory store + idempotent tick. The tick
// rides the ONE dispatch choke point (queue.Enqueue -> DispatchTask) - no
// second enqueue path (R5-family). Cross-process safety: OccurrenceLocker
// (Redis SET NX EX) so two gateway instances never double-fire; nil locker
// = single-instance dev mode (documented loud in gatewayd). A webhook/event
// trigger and the Postgres store land in the F13 full pass (0015 shipped).
package automation

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

type TriggerKind string

const (
	TriggerInterval TriggerKind = "interval"
	TriggerWebhook  TriggerKind = "webhook"
	TriggerEvent    TriggerKind = "event"
)

// TaskTemplate is what a firing automation dispatches. Every firing goes
// through the same DispatchTask as a human-initiated run, so budget (10.4),
// approval (R13 policy gate) and idempotency apply unchanged.
type TaskTemplate struct {
	WorkspaceID string `json:"workspace_id"`
	PrincipalID string `json:"principal_id"`
	TenantID    string `json:"tenant_id,omitempty"`
	Prompt      string `json:"prompt"`
	Lane        string `json:"lane,omitempty"`
	Engine      string `json:"engine,omitempty"`
}

type Trigger struct {
	Kind            TriggerKind `json:"kind"`
	IntervalSeconds int         `json:"interval_seconds,omitempty"` // interval trigger only
	TableSlug       string      `json:"table_slug,omitempty"`       // db_change trigger only
	Ops             []string    `json:"ops,omitempty"`              // insert | update | delete
}

type Automation struct {
	ID             string
	WorkspaceID    string
	Enabled        bool
	Trigger        Trigger
	Template       TaskTemplate
	LastRunID      string
	LastOccurrence string
	LastFiredAt    time.Time
	CreatedAt      time.Time
}

// OccurrenceID buckets time into the trigger's interval so one tick can
// never fire the same occurrence twice, no matter how often it runs.
func OccurrenceID(a Automation, now time.Time) string {
	if a.Trigger.IntervalSeconds <= 0 {
		return ""
	}
	bucket := now.Unix() / int64(a.Trigger.IntervalSeconds)
	return a.ID + ":" + strconv.FormatInt(bucket, 10)
}

// DueForFire is pure: an interval automation is due when it has never fired
// or its interval has elapsed since the last fire. Missed ticks are skipped,
// not compounded (spec section 5).
func DueForFire(a Automation, now time.Time) bool {
	if !a.Enabled || a.Trigger.Kind != TriggerInterval || a.Trigger.IntervalSeconds <= 0 {
		return false
	}
	if a.LastFiredAt.IsZero() {
		return true
	}
	return now.Sub(a.LastFiredAt) >= time.Duration(a.Trigger.IntervalSeconds)*time.Second
}

// Store is the persistence surface. v1 ships the in-memory store; the F13
// full pass adds the Postgres implementation against migration 0015.
type AutomationStore interface {
	Create(ctx context.Context, a Automation) error
	List(ctx context.Context) ([]Automation, error)
	SetEnabled(ctx context.Context, id string, enabled bool) error
	MarkFired(ctx context.Context, id, runID, occurrence string, at time.Time) error
	Get(ctx context.Context, id string) (Automation, error)
}

// InMemoryAutomationStore - F13 v1 store (dev + tests). Documented loudly:
// automation schedules are LOST on restart until the Postgres store lands.
type InMemoryAutomationStore struct {
	mu    sync.Mutex
	items map[string]Automation
}

func NewInMemoryAutomationStore() *InMemoryAutomationStore {
	return &InMemoryAutomationStore{items: map[string]Automation{}}
}

func (s *InMemoryAutomationStore) Create(_ context.Context, a Automation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]Automation{}
	}
	s.items[a.ID] = a
	return nil
}

func (s *InMemoryAutomationStore) List(_ context.Context) ([]Automation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Automation, 0, len(s.items))
	for _, a := range s.items {
		out = append(out, a)
	}
	return out, nil
}

func (s *InMemoryAutomationStore) SetEnabled(_ context.Context, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return fmt.Errorf("automation %s not found", id)
	}
	a.Enabled = enabled
	s.items[id] = a
	return nil
}

func (s *InMemoryAutomationStore) MarkFired(_ context.Context, id, runID, occurrence string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return fmt.Errorf("automation %s not found", id)
	}
	a.LastRunID, a.LastOccurrence, a.LastFiredAt = runID, occurrence, at
	s.items[id] = a
	return nil
}

func (s *InMemoryAutomationStore) Get(_ context.Context, id string) (Automation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return Automation{}, fmt.Errorf("automation %s not found", id)
	}
	return a, nil
}

// acquireOccurrence - cross-process lock when a locker is wired (nil =
// single-instance dev). TTL covers the interval bucket plus a minute.
func acquireOccurrence(ctx context.Context, locker OccurrenceLocker, occ string, a Automation) (bool, error) {
	if locker == nil {
		return true, nil
	}
	ok, err := locker.Acquire(ctx, "aegis:auto:occ:"+occ, time.Duration(a.Trigger.IntervalSeconds)*time.Second+time.Minute)
	if err != nil {
		return false, fmt.Errorf("acquire lock %s: %w", occ, err)
	}
	return ok, nil
}

// Tick fires every due automation exactly once per occurrence. Returns the
// number of runs enqueued. Enqueue errors abort the tick loudly - a queue
// that refuses work is a real fault, not something to skip silently.
func Tick(ctx context.Context, store AutomationStore, enq queue.Enqueuer, locker OccurrenceLocker, newRunID func() string, now time.Time) (int, error) {
	autos, err := store.List(ctx)
	if err != nil {
		return 0, fmt.Errorf("list automations: %w", err)
	}
	fired := 0
	for _, a := range autos {
		if !DueForFire(a, now) {
			continue
		}
		occ := OccurrenceID(a, now)
		if occ == a.LastOccurrence {
			continue // same occurrence already fired (idempotency)
		}
		ok, err := acquireOccurrence(ctx, locker, occ, a)
		if err != nil {
			return fired, err
		}
		if !ok {
			continue // another instance owns this occurrence
		}
		if err := fireAutomation(ctx, store, enq, a, occ, newRunID, now); errors.Is(err, queue.ErrPrincipalSuspended) {
			continue // its account may not run; the others may
		} else if err != nil {
			return fired, err
		}
		fired++
	}
	return fired, nil
}
