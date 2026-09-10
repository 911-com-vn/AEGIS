package budget

import (
	"context"
	"time"
)

// Runtime pricing. Claude Managed Agents bills a session for model tokens, web
// searches AND wall-clock running time ("Session running time, at $0.08 per
// hour"). AEGIS had no time component at all: a run that hung for three hours
// cost nothing in the ledger even though it held a container, CPU and a slot on
// the node. This file closes that gap.
//
// Denomination matches the rest of the package: TENTHS OF CENTS, the unit
// task_budget.spent_cents already uses (the _cents column names are historical;
// see db/migrations/0012_task_budget.sql).

// DefaultRuntimeRate is $0.08 per hour, deliberately the same list price CMA
// publishes, so an operator can compare the two directly.
var DefaultRuntimeRate = RuntimeRate{TenthsPerHour: 800}

// RuntimeRate prices wall-clock execution time.
type RuntimeRate struct {
	// TenthsPerHour is the price in tenths of a cent for one hour of runtime.
	// 800 == 80 cents == $0.08.
	TenthsPerHour int
}

const (
	// maxRuntimeTenthsPerHour keeps the multiply below well inside int64.
	maxRuntimeTenthsPerHour = 1_000_000
	// maxRuntimeDuration bounds a single charge. A node that miscounts a run's
	// duration must not be able to bill a century of runtime in one call.
	maxRuntimeDuration = 365 * 24 * time.Hour
	msPerHour          = int64(3_600_000)
)

// Charge converts a duration into tenths of cents.
//
// Rounds UP. Rounding down would let a task run many short runs for free, which
// is precisely the accounting hole this exists to close. A zero or negative
// duration, or a non-positive rate, charges nothing.
func (r RuntimeRate) Charge(d time.Duration) int {
	if d <= 0 || r.TenthsPerHour <= 0 {
		return 0
	}
	rate := r.TenthsPerHour
	if rate > maxRuntimeTenthsPerHour {
		rate = maxRuntimeTenthsPerHour
	}
	if d > maxRuntimeDuration {
		d = maxRuntimeDuration
	}
	// ceil(ms * rate / msPerHour), integer-only so no float ever touches money.
	num := d.Milliseconds() * int64(rate)
	q := num / msPerHour
	if num%msPerHour != 0 {
		q++
	}
	if q > int64(maxCharge) {
		return maxCharge
	}
	return int(q)
}

// RuntimeAccounting is implemented by backends that can record the runtime
// component SEPARATELY from the model component, so an operator can see how
// much of a task's spend was time rather than tokens.
//
// It is a separate interface on purpose: TaskBudget stays as it is, so existing
// implementors and callers keep compiling.
type RuntimeAccounting interface {
	AddRuntime(ctx context.Context, taskID string, d time.Duration, tenths int) error
	RuntimeTotals(taskID string) (runtimeMs int64, tenths int)
}

// ChargeRuntime prices d at rate and charges it to the task budget.
//
// Ordering is deliberate: the money is charged FIRST (TryCharge), and the
// runtime breakdown is recorded after. If the breakdown write fails the ledger
// total is still correct — only the split between model and time drifts — which
// is the safe direction for a spend ceiling.
//
// It returns the number of tenths actually charged. A zero charge is not sent
// to TryCharge at all, so a caller that reports a very short run does not need
// the task to have a limit configured.
func ChargeRuntime(ctx context.Context, b TaskBudget, taskID string, d time.Duration, rate RuntimeRate) (int, error) {
	amount := rate.Charge(d)
	if amount == 0 {
		return 0, nil
	}
	if err := b.TryCharge(ctx, taskID, amount); err != nil {
		return 0, err
	}
	if ra, ok := b.(RuntimeAccounting); ok {
		if err := ra.AddRuntime(ctx, taskID, d, amount); err != nil {
			return amount, err
		}
	}
	return amount, nil
}

// AddRuntime accumulates the runtime component for the in-memory backend.
func (b *inMemBudget) AddRuntime(_ context.Context, taskID string, d time.Duration, tenths int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runtimeMs == nil {
		b.runtimeMs = map[string]int64{}
		b.runtimeTenths = map[string]int{}
	}
	if d > 0 {
		b.runtimeMs[taskID] += d.Milliseconds()
	}
	if tenths > 0 {
		b.runtimeTenths[taskID] += tenths
	}
	return nil
}

// RuntimeTotals reports the runtime component accumulated for a task.
func (b *inMemBudget) RuntimeTotals(taskID string) (int64, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runtimeMs[taskID], b.runtimeTenths[taskID]
}
