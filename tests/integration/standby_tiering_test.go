// tests/integration/standby_tiering_test.go — F9 Task 3
//
// End-to-end wake/sleep cycle of the StandbyController FSM with the
// deterministic fake clock injection point. Verifies:
//   - depth spike (≥4) emits wake (+1)
//   - 10 minutes idle → ACTIVE → DRAINING → STANDBY (emits "sleep")
//   - 2-minute cooldown (arch §17) blocks re-wake; after cooldown,
//     queue spike is honored.

package integration

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func newStandbyFixture(t *testing.T) (*cluster.StandbyController, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Unix(0, 0)}
	return cluster.NewStandbyController("ws_x", clk), clk
}

func TestStandbyWakeSleepCycle(t *testing.T) {
	sc, clk := newStandbyFixture(t)

	// Baseline: ACTIVE.
	if sc.State() != cluster.StateActive {
		t.Fatalf("initial: got %v want %v", sc.State(), cluster.StateActive)
	}

	// Wake — depth 8 → +2.
	sig := sc.Tick(8, clk)
	if sig.Event != "wake" || sig.CountDelta != 2 {
		t.Errorf("wake: got %+v want event=wake count_delta=2", sig)
	}

	// Walk 10 minutes of depth=0 — should transition ACTIVE → DRAINING
	// → STANDBY.
	for i := 0; i < 10; i++ {
		clk.Advance(time.Minute)
		sig = sc.Tick(0, clk)
	}
	if sig.Event != "sleep" {
		t.Errorf("drain signal: got %+v want event=sleep", sig)
	}
	if sc.State() != cluster.StateDraining {
		t.Fatalf("after 10m idle: got %v want Draining", sc.State())
	}

	// One more tick: DRAINING → STANDBY.
	clk.Advance(time.Second)
	sc.Tick(0, clk)
	if sc.State() != cluster.StateStandby {
		t.Errorf("after drain tick: got %v want Standby", sc.State())
	}

	// Cooldown — try to wake immediately by spiking depth to 8.
	// Must NOT wake until 2 minutes have passed.
	clk.Advance(1 * time.Minute) // only 1m past cooldown start
	sig = sc.Tick(8, clk)
	if sig.Event != "" {
		t.Errorf("expected no signal during cooldown; got %+v", sig)
	}
	if sc.State() != cluster.StateStandby {
		t.Errorf("woke during cooldown — flapping! got %v", sc.State())
	}

	// Advance past cooldown (2m total after STANDBY entry).
	clk.Advance(2 * time.Minute)
	sig = sc.Tick(8, clk)
	if sig.Event != "wake" {
		t.Errorf("post-cooldown wake: got %+v", sig)
	}
	if sc.State() != cluster.StateActive {
		t.Errorf("post-cooldown: got %v want Active", sc.State())
	}
}

func TestStandbyWakeCountDeltaByTier(t *testing.T) {
	sc, _ := newStandbyFixture(t)

	if sig := sc.Tick(4, nil); sig.CountDelta != 1 {
		t.Errorf("depth 4: got count_delta=%d want 1", sig.CountDelta)
	}
	if sig := sc.Tick(7, nil); sig.CountDelta != 1 {
		t.Errorf("depth 7: got count_delta=%d want 1", sig.CountDelta)
	}
	if sig := sc.Tick(8, nil); sig.CountDelta != 2 {
		t.Errorf("depth 8: got count_delta=%d want 2", sig.CountDelta)
	}
	if sig := sc.Tick(20, nil); sig.CountDelta != 2 {
		t.Errorf("depth 20: got count_delta=%d want 2 (cap at 2)", sig.CountDelta)
	}
}

func TestStandbyNoFlapBelowWakeThreshold(t *testing.T) {
	sc, clk := newStandbyFixture(t)
	// depth 3 is below the wake threshold (4) — must NOT emit wake.
	for i := 0; i < 5; i++ {
		clk.Advance(time.Minute)
		sig := sc.Tick(3, clk)
		if sig.Event != "" {
			t.Errorf("depth 3: got %+v want no signal", sig)
		}
	}
	if sc.State() != cluster.StateActive {
		t.Errorf("depth 3 sustained: got %v want Active", sc.State())
	}
}
