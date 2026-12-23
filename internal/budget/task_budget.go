// Package budget implements the per-task budget engine (F6 D8) and
// cycle detector (F6 D6) for the AEGIS Agent Control Surface.
//
// Both subsystems expose interfaces so production backends (Postgres,
// Redis) can be swapped in via the AEGIS_F6_BACKEND env var without
// touching callers.
package budget

import (
	"context"
	"errors"
	"sort"
	"sync"
)

// ErrBudgetExceeded is returned when TryCharge would push spending
// above the limit. The caller MUST respond 429; running tasks are
// allowed to finish per spec §F6.2.
var (
	ErrBudgetExceeded = errors.New("budget: exceeded limit")
	errChargeTooLarge = errors.New("budget: charge amount too large")
)

// maxCharge is a sanity bound on a single TryCharge amount. Anything
// over this in a single call is treated as a programming error
// (spending is denominated in tenths-of-cents; 1e9 ≈ $100,000 — well
// over any realistic per-call charge). This blocks integer-overflow
// bypass of the limit (audit #reflog-20007).
const maxCharge = 1 << 30

// TaskBudget tracks per-task spending. Implementations MUST be safe
// for concurrent use; the in-memory impl uses a sync.Mutex per call.
type TaskBudget interface {
	SetLimit(taskID string, limit int)
	TryCharge(ctx context.Context, taskID string, amount int) error
	Spent(taskID string) int
	Limit(taskID string) int
	OnWarn(cb func(taskID string, pct int))
}

// inMemBudget is the dev fallback implementation. The lock is held
// only across field reads/writes; the OnWarn callback fires on a
// goroutine so a slow callback never blocks TryCharge.
type inMemBudget struct {
	mu     sync.Mutex
	limits map[string]int
	spent  map[string]int
	warnCb func(string, int)
	warned map[string]bool
	// Runtime component, kept separately from spent so a caller can tell time
	// from tokens (see runtime.go).
	runtimeMs     map[string]int64
	runtimeTenths map[string]int
}

// NewInMemoryTaskBudget returns a dev TaskBudget backed by process
// memory. Production deployments use NewPostgresTaskBudget.
func NewInMemoryTaskBudget() TaskBudget {
	return &inMemBudget{limits: map[string]int{}, spent: map[string]int{}, warned: map[string]bool{}}
}

func (b *inMemBudget) SetLimit(id string, limit int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// First-writer-wins: preserve an existing limit to match PostgresTaskBudget (F18-F5).
	if _, exists := b.limits[id]; exists {
		return
	}
	b.limits[id] = limit
}

func (b *inMemBudget) Spent(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent[id]
}

func (b *inMemBudget) Limit(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limits[id]
}

func (b *inMemBudget) OnWarn(cb func(string, int)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.warnCb = cb
}

func (b *inMemBudget) TryCharge(_ context.Context, id string, amount int) error {
	if amount < 0 {
		return errors.New("budget: negative charge")
	}
	if amount > maxCharge {
		return errChargeTooLarge
	}
	b.mu.Lock()
	limit, ok := b.limits[id]
	if !ok {
		b.mu.Unlock()
		return errors.New("budget: no limit for task " + id)
	}
	// Guard against integer overflow on the running sum. With
	// maxCharge capped at 2^30 and a 32-bit int limit (2^31-1), the
	// sum cannot wrap for any reasonable limit value.
	cur := b.spent[id] + amount
	if cur > limit {
		b.mu.Unlock()
		return ErrBudgetExceeded
	}
	b.spent[id] = cur
	pct := 0
	if limit > 0 {
		pct = cur * 100 / limit
	}
	var cb func(string, int)
	if pct >= 80 && !b.warned[id] {
		b.warned[id] = true
		cb = b.warnCb
	}
	b.mu.Unlock()
	if cb != nil {
		// Fire-and-forget so a slow callback never blocks TryCharge.
		go cb(id, pct)
	}
	return nil
}

// sort import kept for future ordering; no-op for F6.
var _ = sort.Strings
