package budget

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRuntimeRateChargeZeroAndNegative(t *testing.T) {
	r := DefaultRuntimeRate
	if got := r.Charge(0); got != 0 {
		t.Fatalf("zero duration must cost nothing, got %d", got)
	}
	if got := r.Charge(-5 * time.Second); got != 0 {
		t.Fatalf("negative duration must cost nothing, got %d", got)
	}
	if got := (RuntimeRate{TenthsPerHour: 0}).Charge(time.Hour); got != 0 {
		t.Fatalf("zero rate must cost nothing, got %d", got)
	}
	if got := (RuntimeRate{TenthsPerHour: -100}).Charge(time.Hour); got != 0 {
		t.Fatalf("negative rate must cost nothing, got %d", got)
	}
}

func TestRuntimeRateChargeExactHour(t *testing.T) {
	// The default rate is $0.08/hour, so one hour is exactly 800 tenths.
	if got := DefaultRuntimeRate.Charge(time.Hour); got != 800 {
		t.Fatalf("one hour at the default rate = 800 tenths, got %d", got)
	}
	if got := DefaultRuntimeRate.Charge(30 * time.Minute); got != 400 {
		t.Fatalf("half an hour = 400 tenths, got %d", got)
	}
}

func TestRuntimeRateRoundsUpNeverDown(t *testing.T) {
	// Rounding down would let a task run thousands of sub-second runs for free,
	// which is the accounting hole this exists to close.
	if got := DefaultRuntimeRate.Charge(time.Second); got != 1 {
		t.Fatalf("one second must round up to 1 tenth, got %d", got)
	}
	if got := DefaultRuntimeRate.Charge(time.Millisecond); got != 1 {
		t.Fatalf("one millisecond must still round up to 1 tenth, got %d", got)
	}
	// Just under an hour must not be billed as a whole hour less anything.
	if got := DefaultRuntimeRate.Charge(time.Hour - time.Millisecond); got != 800 {
		t.Fatalf("just under an hour = 800 tenths, got %d", got)
	}
	// Just over an hour must cross into the next tenth, not stay at 800.
	if got := DefaultRuntimeRate.Charge(time.Hour + time.Millisecond); got != 801 {
		t.Fatalf("just over an hour = 801 tenths, got %d", got)
	}
}

func TestRuntimeRateClampsHostileInputs(t *testing.T) {
	huge := RuntimeRate{TenthsPerHour: 1 << 40}
	got := huge.Charge(100 * 365 * 24 * time.Hour)
	if got <= 0 || got > maxCharge {
		t.Fatalf("clamped charge must stay inside (0, maxCharge], got %d", got)
	}
	// A zero-ish normalisation: the clamp must not panic or wrap negative.
	if got := huge.Charge(time.Nanosecond); got < 0 {
		t.Fatalf("charge wrapped negative: %d", got)
	}
}

func TestChargeRuntimeRecordsTheBreakdown(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_1", 10_000)
	ctx := context.Background()

	n, err := ChargeRuntime(ctx, b, "tsk_1", 30*time.Minute, DefaultRuntimeRate)
	if err != nil {
		t.Fatalf("ChargeRuntime: %v", err)
	}
	if n != 400 {
		t.Fatalf("30 minutes = 400 tenths, got %d", n)
	}
	if got := b.Spent("tsk_1"); got != 400 {
		t.Fatalf("the charge must land in Spent, got %d", got)
	}
	ra, ok := b.(RuntimeAccounting)
	if !ok {
		t.Fatal("the in-memory backend must implement RuntimeAccounting")
	}
	ms, tenths := ra.RuntimeTotals("tsk_1")
	if ms != (30 * time.Minute).Milliseconds() {
		t.Fatalf("runtime_ms = %d, want %d", ms, (30 * time.Minute).Milliseconds())
	}
	if tenths != 400 {
		t.Fatalf("runtime tenths = %d, want 400", tenths)
	}
}

func TestChargeRuntimeAccumulatesAcrossRuns(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_2", 10_000)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := ChargeRuntime(ctx, b, "tsk_2", time.Hour, DefaultRuntimeRate); err != nil {
			t.Fatalf("charge %d: %v", i, err)
		}
	}
	if got := b.Spent("tsk_2"); got != 2400 {
		t.Fatalf("three hours = 2400 tenths, got %d", got)
	}
	ra := b.(RuntimeAccounting)
	ms, tenths := ra.RuntimeTotals("tsk_2")
	if ms != 3*(time.Hour).Milliseconds() {
		t.Fatalf("runtime_ms = %d, want %d", ms, 3*(time.Hour).Milliseconds())
	}
	if tenths != 2400 {
		t.Fatalf("runtime tenths = %d, want 2400", tenths)
	}
}

func TestChargeRuntimeHonoursTheLimit(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_3", 100) // 100 tenths == 10 cents
	ctx := context.Background()

	// Two hours costs 1600 tenths, well past the limit.
	n, err := ChargeRuntime(ctx, b, "tsk_3", 2*time.Hour, DefaultRuntimeRate)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v (charged %d)", err, n)
	}
	if n != 0 {
		t.Fatalf("a rejected charge must report 0, got %d", n)
	}
	if got := b.Spent("tsk_3"); got != 0 {
		t.Fatalf("a rejected charge must not move Spent, got %d", got)
	}
	// And the breakdown must not have been recorded either: charging happens
	// first, so a failure there leaves both sides untouched.
	ms, tenths := b.(RuntimeAccounting).RuntimeTotals("tsk_3")
	if ms != 0 || tenths != 0 {
		t.Fatalf("rejected charge leaked into the breakdown: ms=%d tenths=%d", ms, tenths)
	}
}

func TestChargeRuntimeSkipsZeroCharges(t *testing.T) {
	// A zero-cost run must not require the task to have a budget at all,
	// otherwise reporting a 0-duration run would error on every unbudgeted task.
	b := NewInMemoryTaskBudget()
	ctx := context.Background()
	n, err := ChargeRuntime(ctx, b, "tsk_unbudgeted", 0, DefaultRuntimeRate)
	if err != nil {
		t.Fatalf("a zero charge must not need a limit, got %v", err)
	}
	if n != 0 {
		t.Fatalf("zero duration charges nothing, got %d", n)
	}
}

func TestChargeRuntimeWorksWithoutAccountingBackend(t *testing.T) {
	// A backend that only implements TaskBudget must still be chargeable.
	b := &budgetOnly{limit: 10_000}
	ctx := context.Background()
	n, err := ChargeRuntime(ctx, b, "tsk_4", time.Hour, DefaultRuntimeRate)
	if err != nil {
		t.Fatalf("ChargeRuntime: %v", err)
	}
	if n != 800 || b.spent != 800 {
		t.Fatalf("want 800 charged, got n=%d spent=%d", n, b.spent)
	}
}

// budgetOnly implements TaskBudget and deliberately NOT RuntimeAccounting.
type budgetOnly struct {
	limit int
	spent int
}

func (b *budgetOnly) SetLimit(string, int)     {}
func (b *budgetOnly) Spent(string) int         { return b.spent }
func (b *budgetOnly) Limit(string) int         { return b.limit }
func (b *budgetOnly) OnWarn(func(string, int)) {}
func (b *budgetOnly) TryCharge(_ context.Context, _ string, n int) error {
	if b.spent+n > b.limit {
		return ErrBudgetExceeded
	}
	b.spent += n
	return nil
}
