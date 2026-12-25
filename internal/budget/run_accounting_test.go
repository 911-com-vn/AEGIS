package budget

import (
	"sync"
	"testing"
	"time"
)

// RunAccountant is the piece that makes TaskBudget real: it is the only
// production caller of TryCharge. Before it, the engine and schema existed and
// nothing in a running gateway ever charged. These tests are therefore about
// money actually moving, not about an interface being satisfied.

func TestTenthsFromUSDRoundsUpAndClamps(t *testing.T) {
	if got := TenthsFromUSD(0); got != 0 {
		t.Fatalf("zero costs nothing, got %d", got)
	}
	if got := TenthsFromUSD(-5); got != 0 {
		t.Fatalf("negative costs nothing, got %d", got)
	}
	if got := TenthsFromUSD(0.42); got != 420 {
		t.Fatalf("0.42 USD = 420 tenths, got %d", got)
	}
	if got := TenthsFromUSD(1); got != 1000 {
		t.Fatalf("1 USD = 1000 tenths, got %d", got)
	}
	// Rounds UP: a stream of sub-tenth runs must not be free.
	if got := TenthsFromUSD(0.0005); got != 1 {
		t.Fatalf("half a tenth must round up to 1, got %d", got)
	}
	if got := TenthsFromUSD(1e12); got != maxCharge {
		t.Fatalf("an absurd cost must clamp to maxCharge, got %d", got)
	}
}

func TestRunAccountantWithoutBudgetIsInert(t *testing.T) {
	// A nil budget must be usable, not a nil-pointer panic inside a NATS
	// callback.
	var a *RunAccountant
	a.Observe(RunEvent{RunID: "run_x", TaskID: "tsk_x", Type: "completed"})
	b := NewRunAccountant(nil, DefaultRuntimeRate)
	b.Observe(RunEvent{RunID: "run_x", TaskID: "tsk_x", Type: "completed"})
	if b.TrackedRuns() != 0 {
		t.Fatal("a budget-less accountant must not track runs")
	}
}

func TestRunAccountantChargesModelCostOnTerminal(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_cost", 100000)
	// Runtime rate 0 isolates the model component, so the arithmetic is exact.
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})

	a.Observe(RunEvent{RunID: "run_cost", TaskID: "tsk_cost", Type: "started", OccurredAt: time.Now()})
	if got := b.Spent("tsk_cost"); got != 0 {
		t.Fatalf("a non-terminal event must not charge, got %d", got)
	}

	a.Observe(RunEvent{RunID: "run_cost", TaskID: "tsk_cost", Type: "completed", CostUSD: 0.42})
	if got := b.Spent("tsk_cost"); got != 420 {
		t.Fatalf("0.42 USD must charge 420 tenths, got %d", got)
	}
}

func TestRunAccountantChargesRuntimeFromFirstSighting(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_rt", 100000)
	a := NewRunAccountant(b, DefaultRuntimeRate) // 800 tenths/hour

	a.Observe(RunEvent{RunID: "run_rt", TaskID: "tsk_rt", Type: "started", OccurredAt: time.Now().Add(-time.Hour)})
	// No model cost: the whole charge is wall-clock time.
	a.Observe(RunEvent{RunID: "run_rt", TaskID: "tsk_rt", Type: "completed"})

	ms, tenths := b.(RuntimeAccounting).RuntimeTotals("tsk_rt")
	if ms < int64(59*time.Minute/time.Millisecond) || ms > int64(61*time.Minute/time.Millisecond) {
		t.Fatalf("runtime_ms = %d, want about one hour", ms)
	}
	if tenths < 795 || tenths > 805 {
		t.Fatalf("one hour at 800 tenths/hour should charge about 800, got %d", tenths)
	}
	if got := b.Spent("tsk_rt"); got < 795 || got > 805 {
		t.Fatalf("spent = %d, want about 800", got)
	}
}

func TestRunAccountantTerminalWithoutTaskIDDoesNotCharge(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_orphan", 100000)
	a := NewRunAccountant(b, DefaultRuntimeRate)
	// An event with no task attribution cannot be billed to anyone; charging
	// a guessed task would corrupt an unrelated ceiling.
	a.Observe(RunEvent{RunID: "run_orphan", Type: "completed", CostUSD: 9.99})
	if got := b.Spent("tsk_orphan"); got != 0 {
		t.Fatalf("an unattributed run must charge nothing, got %d", got)
	}
}

func TestRunAccountantRemembersTaskIDFromEarlierEvents(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_mem", 100000)
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})
	// The daemon emits task_id on every event, but a terminal event arriving
	// without it must still be billed to the run it closes.
	a.Observe(RunEvent{RunID: "run_mem", TaskID: "tsk_mem", Type: "started", OccurredAt: time.Now()})
	a.Observe(RunEvent{RunID: "run_mem", Type: "failed", CostUSD: 0.1})
	if got := b.Spent("tsk_mem"); got != 100 {
		t.Fatalf("spent = %d, want 100", got)
	}
}

func TestRunAccountantDropsClosedRuns(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_leak", 100000)
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})
	for i := 0; i < 5; i++ {
		id := "run_leak_" + string(rune('a'+i))
		a.Observe(RunEvent{RunID: id, TaskID: "tsk_leak", Type: "started", OccurredAt: time.Now()})
	}
	if a.TrackedRuns() != 5 {
		t.Fatalf("tracked = %d, want 5", a.TrackedRuns())
	}
	for i := 0; i < 5; i++ {
		id := "run_leak_" + string(rune('a'+i))
		a.Observe(RunEvent{RunID: id, TaskID: "tsk_leak", Type: "completed"})
	}
	if a.TrackedRuns() != 0 {
		t.Fatalf("closed runs must be dropped, still tracking %d", a.TrackedRuns())
	}
}

func TestRunAccountantNormalizesDottedEventTypes(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_dot", 100000)
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})
	// The arch 5.2 catalog uses run.finished; the daemon emits the short form.
	// Both must be seen as terminal or a charge is silently lost.
	a.Observe(RunEvent{RunID: "run_dot", TaskID: "tsk_dot", Type: "run.started", OccurredAt: time.Now()})
	if got := b.Spent("tsk_dot"); got != 0 {
		t.Fatalf("run.started must not be terminal, charged %d", got)
	}
	a.Observe(RunEvent{RunID: "run_dot", TaskID: "tsk_dot", Type: "run.finished", CostUSD: 0.25})
	if got := b.Spent("tsk_dot"); got != 250 {
		t.Fatalf("run.finished must be terminal and charge 250, got %d", got)
	}
	if a.TrackedRuns() != 0 {
		t.Fatal("run.finished must close the run")
	}
}

func TestRunAccountantRespectsTheCeiling(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_cap", 100) // 10 cents
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})
	a.Observe(RunEvent{RunID: "run_cap", TaskID: "tsk_cap", Type: "started", OccurredAt: time.Now()})
	// 1 USD = 1000 tenths, far past a 100-tenth ceiling. Observe must absorb
	// the refusal rather than propagate it into the NATS callback.
	a.Observe(RunEvent{RunID: "run_cap", TaskID: "tsk_cap", Type: "completed", CostUSD: 1.0})
	if got := b.Spent("tsk_cap"); got != 0 {
		t.Fatalf("an over-ceiling charge must be refused whole, spent = %d", got)
	}
}

func TestRunAccountantIsRaceFreeUnderConcurrentRuns(t *testing.T) {
	// NATS delivers on its own goroutine, and JetStream plus core-NATS paths
	// can both be live. Run with -race.
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_conc", 10_000_000)
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})

	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "run_conc_" + string(rune('A'+i%26)) + string(rune('0'+i/26))
			a.Observe(RunEvent{RunID: id, TaskID: "tsk_conc", Type: "started", OccurredAt: time.Now()})
			a.Observe(RunEvent{RunID: id, TaskID: "tsk_conc", Type: "completed", CostUSD: 0.01})
		}(i)
	}
	wg.Wait()

	if got := b.Spent("tsk_conc"); got != n*10 {
		t.Fatalf("spent = %d, want %d - a lost update would show here", got, n*10)
	}
	if a.TrackedRuns() != 0 {
		t.Fatalf("tracked = %d, want 0", a.TrackedRuns())
	}
}

func TestRunAccountantChargesCostReportedMidRun(t *testing.T) {
	b := NewInMemoryTaskBudget()
	b.SetLimit("tsk_mid", 100000)
	a := NewRunAccountant(b, RuntimeRate{TenthsPerHour: 0})
	a.Observe(RunEvent{RunID: "run_mid", TaskID: "tsk_mid", Type: "started"})
	// claude reports the cost on a note; the terminal event carries none. The
	// note can be redelivered and must be charged once.
	for i := 0; i < 2; i++ {
		a.Observe(RunEvent{RunID: "run_mid", TaskID: "tsk_mid", Type: "note", CostUSD: 1.25})
	}
	a.Observe(RunEvent{RunID: "run_mid", TaskID: "tsk_mid", Type: "completed"})
	if got, want := b.Spent("tsk_mid"), TenthsFromUSD(1.25); got != want {
		t.Fatalf("spent %d, want %d", got, want)
	}
}
