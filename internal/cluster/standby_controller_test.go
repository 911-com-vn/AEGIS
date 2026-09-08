package cluster

import (
	"testing"
	"time"
)

type fakeClock struct{ T time.Time }

func (c *fakeClock) Now() time.Time                 { return c.T }
func (c *fakeClock) Advance(d time.Duration)        { c.T = c.T.Add(d) }

func newCtrl(t *testing.T) (*StandbyController, *fakeClock) {
	t.Helper()
	clk := &fakeClock{T: time.Unix(0, 0)}
	return NewStandbyController("ws_x", clk), clk
}

func TestStandbyActiveAtZeroQueue(t *testing.T) {
	sc, _ := newCtrl(t)
	if got := sc.State(); got != StateActive {
		t.Errorf("initial state: got %v want %v", got, StateActive)
	}
}

func TestStandbyWakesWhenQueueSpikes(t *testing.T) {
	sc, clk := newCtrl(t)
	// idle counter primed (depth=0 first tick sets idleSince)
	sc.Tick(0, clk)
	for i := 0; i < 5; i++ {
		clk.Advance(time.Minute)
		sc.Tick(0, clk)
	}
	if sc.State() != StateActive {
		t.Fatalf("setup: should still be active at depth=0; got %v", sc.State())
	}
	// depth spikes to 5 → emits wake signal, count_delta=1
	wake := sc.Tick(5, clk)
	if wake.Event != "wake" || wake.CountDelta != 1 {
		t.Errorf("wake: got %+v want event=wake count_delta=1", wake)
	}
	if wake.Workspace != "ws_x" {
		t.Errorf("workspace: got %q want ws_x", wake.Workspace)
	}
}

func TestStandbyWakesPlusTwoAtDepthEight(t *testing.T) {
	sc, _ := newCtrl(t)
	wake := sc.Tick(8, nil)
	if wake.CountDelta != 2 {
		t.Errorf("depth 8: got count_delta=%d want 2", wake.CountDelta)
	}
}

func TestStandbyDrainsAfterIdle(t *testing.T) {
	sc, clk := newCtrl(t)
	// 9 minutes of depth=0 — still active (need 10)
	for i := 0; i < 9; i++ {
		clk.Advance(time.Minute)
		sc.Tick(0, clk)
	}
	if sc.State() != StateActive {
		t.Fatalf("after 9m idle: got %v want %v", sc.State(), StateActive)
	}
	// 10th minute: ACTIVE → DRAINING
	clk.Advance(time.Minute)
	sc.Tick(0, clk)
	if sc.State() != StateDraining {
		t.Errorf("after 10m idle: got %v want %v", sc.State(), StateDraining)
	}
	// next tick: DRAINING → STANDBY
	clk.Advance(time.Second)
	sc.Tick(0, clk)
	if sc.State() != StateStandby {
		t.Errorf("after drain tick: got %v want %v", sc.State(), StateStandby)
	}
}

func TestStandbyHysteresisPreventsFlapping(t *testing.T) {
	sc, clk := newCtrl(t)
	// force a wake → drain → standby cycle
	sc.Tick(8, nil)
	// 10 minutes idle → DRAINING; one more tick → STANDBY
	for i := 0; i < 10; i++ {
		clk.Advance(time.Minute)
		sc.Tick(0, clk)
	}
	clk.Advance(time.Second)
	sc.Tick(0, clk)
	if sc.State() != StateStandby {
		t.Fatalf("setup: got %v want Standby", sc.State())
	}
	// queue depth spikes within the 2-minute cooldown — must NOT wake
	sig := sc.Tick(8, clk)
	if sig.Event != "" {
		t.Errorf("expected no signal during cooldown; got %+v", sig)
	}
	if sc.State() != StateStandby {
		t.Errorf("woke during cooldown — flapping! state=%v", sc.State())
	}
	// advance past cooldown, then wake is allowed
	clk.Advance(3 * time.Minute)
	sig = sc.Tick(8, clk)
	if sig.Event != "wake" {
		t.Errorf("post-cooldown wake failed: sig=%+v state=%v", sig, sc.State())
	}
	if sc.State() != StateActive {
		t.Errorf("post-cooldown: state=%v want active", sc.State())
	}
}

func TestStandbyStateString(t *testing.T) {
	if got := StateActive.String(); got != "active" {
		t.Errorf("active.String: got %q", got)
	}
	if got := StateStandby.String(); got != "standby" {
		t.Errorf("standby.String: got %q", got)
	}
}
