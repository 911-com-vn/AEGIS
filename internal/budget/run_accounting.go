package budget

import (
	"context"
	"log"
	"math"
	"strings"
	"sync"
	"time"
)

// Run accounting: the piece that turns run events into money.
//
// Before this, TaskBudget had no production caller at all - the engine, the
// schema and the tests existed, and nothing in a running gateway ever charged
// a cent. A spend ceiling nobody consults is a comment, not a control.
//
// The gateway already sees every run event on the wire, so this is where the
// two halves meet: a task declares a limit at dispatch, and every terminal run
// event charges what that run actually consumed.

// TenthsPerUSD converts money to the budget unit. Spending is denominated in
// TENTHS OF CENTS (see db/migrations/0012_task_budget.sql), so one dollar is
// 100 cents = 1000 tenths.
const TenthsPerUSD = 1000

// TenthsFromUSD converts a dollar amount to tenths of cents, rounding UP.
//
// Rounding up is deliberate for a ceiling: rounding down lets a stream of
// sub-tenth runs cost nothing at all.
func TenthsFromUSD(usd float64) int {
	if usd <= 0 {
		return 0
	}
	n := int(math.Ceil(usd * TenthsPerUSD))
	if n > maxCharge {
		return maxCharge
	}
	return n
}

// RunEvent is the subset of an AEGIS envelope the accounting path needs.
//
// It is defined here rather than in cmd/gateway so the observer interface and
// its implementation share one type without an import cycle.
type RunEvent struct {
	RunID      string
	TaskID     string
	Type       string
	CostUSD    float64
	OccurredAt time.Time
	// StartedAt is when the run first reported something, if that is known.
	StartedAt time.Time
}

// RunCharger is a TaskBudget that charges a run once, however many gateways see
// it end. Each part is refused by itself when it exceeds the limit.
type RunCharger interface {
	ChargeRun(ctx context.Context, runID, taskID string, model int, runtime time.Duration, runtimeCharge int) error
}

// RunObserver receives every run event the gateway consumes. A nil observer is
// valid and means "accounting disabled".
type RunObserver interface {
	Observe(RunEvent)
}

// maxTrackedRuns bounds the run book. The gateway is long-lived and run ids
// are unbounded, so without a cap the map is a slow leak. Ten thousand
// in-flight runs is far beyond any realistic fleet.
const maxTrackedRuns = 10000

type trackedRun struct {
	taskID    string
	startedAt time.Time
	// costUSD is the highest model cost reported so far. An engine may report
	// it on a mid-run note and leave it off the terminal event.
	costUSD float64
}

// RunAccountant charges a task budget from observed run events.
//
// It is safe for concurrent use: NATS delivers on its own goroutine and the
// JetStream and core-NATS paths can both be live.
type RunAccountant struct {
	mu     sync.Mutex
	budget TaskBudget
	rate   RuntimeRate
	runs   map[string]trackedRun
}

// NewRunAccountant returns an accountant. A nil budget disables charging, which
// keeps every caller free of nil checks; Observe then does nothing.
func NewRunAccountant(b TaskBudget, rate RuntimeRate) *RunAccountant {
	return &RunAccountant{budget: b, rate: rate, runs: map[string]trackedRun{}}
}

// normalizeType strips the "run." domain prefix so "run.finished" and
// "finished" are the same event. The daemon emits the short form on the wire
// while the arch 5.2 catalog names the dotted form; accepting both means
// neither side has to change.
func normalizeType(t string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(t)), "run.")
}

// IsTerminal reports whether an event type ends a run.
func IsTerminal(t string) bool {
	switch normalizeType(t) {
	case "completed", "finished", "failed", "orphaned", "cancelled":
		return true
	}
	return false
}

// Observe records or closes out a run.
//
// Errors are logged, never returned: this runs inside a NATS delivery callback
// and failing to charge must not lose the event or kill the consumer.
func (a *RunAccountant) Observe(ev RunEvent) {
	if a == nil || a.budget == nil || ev.RunID == "" {
		return
	}
	started := ev.StartedAt
	if started.IsZero() {
		started = ev.OccurredAt
	}
	if started.IsZero() {
		started = time.Now()
	}

	a.mu.Lock()
	prev, seen := a.runs[ev.RunID]
	taskID := ev.TaskID
	if taskID == "" {
		taskID = prev.taskID
	}
	if !seen {
		if len(a.runs) >= maxTrackedRuns {
			a.evictOldestLocked()
		}
		a.runs[ev.RunID] = trackedRun{taskID: taskID, startedAt: started}
	}
	entry := a.runs[ev.RunID]
	if started.Before(entry.startedAt) {
		entry.startedAt = started
	}
	if entry.taskID == "" {
		entry.taskID = taskID
	}
	if ev.CostUSD > entry.costUSD {
		entry.costUSD = ev.CostUSD
	}
	a.runs[ev.RunID] = entry
	prev = entry
	ter := IsTerminal(ev.Type)
	if ter {
		delete(a.runs, ev.RunID)
	}
	a.mu.Unlock()

	if !ter || taskID == "" {
		return
	}

	if once, ok := a.budget.(RunCharger); ok {
		ran := time.Since(prev.startedAt)
		if !ev.StartedAt.IsZero() && ev.OccurredAt.After(prev.startedAt) {
			ran = ev.OccurredAt.Sub(prev.startedAt)
		}
		if err := once.ChargeRun(context.Background(), ev.RunID, taskID, TenthsFromUSD(prev.costUSD), max(ran, 0), a.rate.Charge(ran)); err != nil {
			log.Printf("budget: run %s task %s: %v", ev.RunID, taskID, err)
		}
		return
	}

	// Model cost, then wall-clock runtime. Both go through the same ceiling,
	// so whichever crosses the limit first stops further spending.
	if tenths := TenthsFromUSD(prev.costUSD); tenths > 0 {
		if err := a.budget.TryCharge(context.Background(), taskID, tenths); err != nil {
			log.Printf("budget: run %s task %s model charge %d tenths refused: %v", ev.RunID, taskID, tenths, err)
		}
	}
	dur := time.Since(prev.startedAt)
	if dur <= 0 {
		dur = 0
	}
	if _, err := ChargeRuntime(context.Background(), a.budget, taskID, dur, a.rate); err != nil {
		log.Printf("budget: run %s task %s runtime charge refused: %v", ev.RunID, taskID, err)
	}
}

// evictOldestLocked drops the run that started longest ago. Caller holds mu.
func (a *RunAccountant) evictOldestLocked() {
	var oldestID string
	var oldest time.Time
	for id, r := range a.runs {
		if oldestID == "" || r.startedAt.Before(oldest) {
			oldestID, oldest = id, r.startedAt
		}
	}
	if oldestID != "" {
		delete(a.runs, oldestID)
	}
}

// TrackedRuns reports how many runs are currently open. Exposed for tests and
// for a future metric; the map is otherwise unobservable.
func (a *RunAccountant) TrackedRuns() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.runs)
}
