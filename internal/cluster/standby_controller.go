// Package cluster (standby_controller.go) — F9 standby tiering FSM.
//
// Per workspace, the controller drives a 3-state machine:
//
//   ACTIVE → DRAINING → STANDBY → ACTIVE
//
//   ACTIVE:   serving traffic
//   DRAINING: queue depth has been 0 for 10 minutes (transitioning
//             to standby; cluster controller should drain in-flight)
//   STANDBY:  parked; wakes back to ACTIVE on queue depth ≥ 4
//
// Hysteresis: a 2-minute cooldown after STANDBY prevents flapping
// (no immediate re-wake, even on sudden queue spikes; arch §17).
//
// The cluster controller (internal/cluster) consumes the emitted
// Signals to actually add or remove nodes; this FSM is the policy.

package cluster

import (
	"sync"
	"time"
)

// State enumerates the FSM state of a single standby.
type State int

const (
	StateActive   State = iota // serving traffic
	StateDraining              // idle sustained, scaling down
	StateStandby               // parked
)

func (s State) String() string {
	switch s {
	case StateActive:
		return "active"
	case StateDraining:
		return "draining"
	case StateStandby:
		return "standby"
	}
	return "unknown"
}

// Signal is emitted on FSM transitions. The cluster controller
// subscribes (NATS subject `aegis.v1.<workspace>.control.standby`,
// per spec §F9.4) and adds/removes nodes accordingly.
type Signal struct {
	Event      string    `json:"event"` // "wake" | "sleep"
	Workspace  string    `json:"workspace"`
	CountDelta int       `json:"count_delta"` // +1 / +2 (wake) or 0 (sleep)
	At         time.Time `json:"at"`
}

// Clock abstracts time.Now so tests run deterministically.
type Clock interface {
	Now() time.Time
}

// realClock is the production time source.
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// NewClock returns the production clock.
func NewClock() Clock { return realClock{} }

// StandbyController is a 3-state FSM for per-workspace standby
// tiering. The cluster consumes Signals to actually add or
// remove nodes; this object is the policy.
type StandbyController struct {
	workspace string
	mu        sync.Mutex
	state     State
	clock     Clock

	// bookkeeping times
	idleSince     time.Time // depth=0 observed since
	drainingSince time.Time
	cooldownUntil time.Time
	vmWake        *VMWakeRegistry
}

// NewStandbyController creates a controller in StateActive.
// Pass nil clock to use the real time source.
func NewStandbyController(workspace string, clock Clock) *StandbyController {
	if clock == nil {
		clock = NewClock()
	}
	return &StandbyController{
		workspace: workspace,
		state:     StateActive,
		clock:     clock,
		idleSince: clock.Now(),
		vmWake:    NewVMWakeRegistry(),
	}
}

// RegisterVMWake records a VM wake-pairing mapping (#85) and evaluates whether
// an inbound verified event should wake the VM (#153).
func (s *StandbyController) RegisterVMWake(p VMWakePairing, eventVerified bool) bool {
	if s.vmWake == nil {
		s.vmWake = NewVMWakeRegistry()
	}
	s.vmWake.Set(p)
	return ShouldWakeForEvent(p.Asleep, eventVerified)
}

// State returns the current FSM state (safe to call from any goroutine).
func (s *StandbyController) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Tick advances the FSM with the current queue depth and returns
// the transition Signal (zero-valued if no transition).
//
// Thresholds (spec §F9.4):
//
//   depth 4-8   → wake +1
//   depth 8+    → wake +2
//   depth 0 sustained 10m → ACTIVE → DRAINING
//   DRAINING emits "sleep" once on entry, then transitions to STANDBY
//     on the next tick (the 2m cooldown semantics from the spec are
//     realized via the cooldownUntil timestamp on STANDBY)
//   STANDBY + queue depth ≥ 4 after cooldown → wake (+1 or +2)
func (s *StandbyController) Tick(queueDepth int, clock Clock) Signal {
	if clock == nil {
		clock = s.clock
	}
	now := clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	switch s.state {
	case StateActive:
		switch {
		case queueDepth >= 4:
			delta := 1
			if queueDepth >= 8 {
				delta = 2
			}
			s.cooldownUntil = now.Add(2 * time.Minute)
			// Wake path — depth>=4 is no longer the idle baseline. The
			// next depth=0 tick will start a fresh idle window; we don't
			// reset idleSince here (it's still meaningful if it was set).
			return Signal{Event: "wake", Workspace: s.workspace, CountDelta: delta, At: now}
		case queueDepth == 0:
			// First observation of depth=0 in this ACTIVE session — stamp it.
			if s.idleSince.IsZero() {
				s.idleSince = now
				return Signal{}
			}
			if now.Sub(s.idleSince) >= 10*time.Minute {
				s.state = StateDraining
				s.drainingSince = now
				return Signal{Event: "sleep", Workspace: s.workspace, CountDelta: 0, At: now}
			}
			return Signal{}
		default:
			// depth 1-3 is "active but not busy" — clear any pending
			// idle window so the next depth=0 begins a fresh 10-minute
			// countdown (per spec §F9.4: empty for >10m drains, not
			// "1-3 for >10m").
			s.idleSince = time.Time{}
			return Signal{}
		}

	case StateDraining:
		// Enter STANDBY one tick later; the 2m cooldown semantics
		// begin on STANDBY entry (not here).
		s.state = StateStandby
		s.cooldownUntil = now.Add(2 * time.Minute)
		return Signal{Event: "sleep", Workspace: s.workspace, CountDelta: 0, At: now}

	case StateStandby:
		if now.Before(s.cooldownUntil) {
			return Signal{} // cooldown — no transitions
		}
		if queueDepth >= 4 {
			delta := 1
			if queueDepth >= 8 {
				delta = 2
			}
			s.state = StateActive
			s.idleSince = time.Time{}
			s.cooldownUntil = now.Add(2 * time.Minute)
			return Signal{Event: "wake", Workspace: s.workspace, CountDelta: delta, At: now}
		}
		return Signal{}
	}
	return Signal{}
}
