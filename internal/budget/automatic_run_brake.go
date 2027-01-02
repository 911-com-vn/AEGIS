package budget

import (
	"sync"
	"time"
)

// BrakeState represents the 3 states of AutomaticRunBrake (M8.2 / PC-12).
type BrakeState string

const (
	BrakeClosed   BrakeState = "closed"
	BrakeOpen     BrakeState = "open"
	BrakeHalfOpen BrakeState = "half_open"
)

// DefaultHalfOpenRamp defines the progressive background runs/minute ceiling
// while recovering from an outage: 2 -> 4 -> 8 -> 16 -> 64 -> closed.
var DefaultHalfOpenRamp = []int{2, 4, 8, 16, 64}

// BrakeConfig tunes AutomaticRunBrake thresholds. Zero values use safe defaults.
type BrakeConfig struct {
	FailureThreshold int
	Cooldown         time.Duration
	HalfOpenRamp     []int
	SuccessesPerStep int
	Now              func() time.Time
}

// BrakeDecision is the result of evaluating AutomaticRunBrake.Allow.
type BrakeDecision struct {
	Allowed         bool
	Exempt          bool
	State           BrakeState
	RateLimitPerMin int
	RetryAfter      time.Duration
	Reason          string
}

type brakeKey struct {
	workspaceID string
	provider    string
}

type brakeEntry struct {
	state           BrakeState
	consecutiveFail int
	openedAt        time.Time
	rampStep        int
	stepSuccesses   int
	admissions      []time.Time
}

// AutomaticRunBrake is a 3-state (closed/open/half_open) circuit breaker keyed
// by (workspaceID, provider) that throttles failing background automations
// while maintaining a 100% exemption for interactive human work.
type AutomaticRunBrake struct {
	mu      sync.Mutex
	cfg     BrakeConfig
	entries map[brakeKey]*brakeEntry
}

// NewAutomaticRunBrake creates an AutomaticRunBrake with safe defaults.
func NewAutomaticRunBrake(cfg BrakeConfig) *AutomaticRunBrake {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 5
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 5 * time.Minute
	}
	if len(cfg.HalfOpenRamp) == 0 {
		cfg.HalfOpenRamp = append([]int(nil), DefaultHalfOpenRamp...)
	} else {
		cfg.HalfOpenRamp = append([]int(nil), cfg.HalfOpenRamp...)
	}
	if cfg.SuccessesPerStep <= 0 {
		cfg.SuccessesPerStep = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &AutomaticRunBrake{
		cfg:     cfg,
		entries: make(map[brakeKey]*brakeEntry),
	}
}

func (b *AutomaticRunBrake) entryLocked(workspaceID, provider string) *brakeEntry {
	k := brakeKey{workspaceID: workspaceID, provider: provider}
	e, ok := b.entries[k]
	if !ok {
		e = &brakeEntry{state: BrakeClosed}
		b.entries[k] = e
	}
	return e
}

func (b *AutomaticRunBrake) refreshStateLocked(e *brakeEntry, now time.Time) {
	if e.state == BrakeOpen && !now.Before(e.openedAt.Add(b.cfg.Cooldown)) {
		e.state = BrakeHalfOpen
		e.rampStep = 0
		e.stepSuccesses = 0
		e.admissions = nil
	}
}

func pruneMinuteWindow(ts []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-time.Minute)
	n := 0
	for _, t := range ts {
		if t.After(cutoff) {
			ts[n] = t
			n++
		}
	}
	return ts[:n]
}

// Allow checks whether a run may proceed. Interactive human work
// (isPersonWork == true) is 100% exempt regardless of brake state.
func (b *AutomaticRunBrake) Allow(workspaceID, provider string, isPersonWork bool) BrakeDecision {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.cfg.Now()
	e := b.entryLocked(workspaceID, provider)
	b.refreshStateLocked(e, now)

	if isPersonWork {
		return BrakeDecision{
			Allowed: true,
			Exempt:  true,
			State:   e.state,
			Reason:  "person_work_exempt",
		}
	}

	switch e.state {
	case BrakeClosed:
		return BrakeDecision{Allowed: true, State: BrakeClosed, Reason: "brake_closed"}
	case BrakeOpen:
		retry := e.openedAt.Add(b.cfg.Cooldown).Sub(now)
		if retry < 0 {
			retry = 0
		}
		return BrakeDecision{
			Allowed:    false,
			State:      BrakeOpen,
			RetryAfter: retry,
			Reason:     "brake_open",
		}
	case BrakeHalfOpen:
		limit := b.cfg.HalfOpenRamp[e.rampStep]
		e.admissions = pruneMinuteWindow(e.admissions, now)
		if len(e.admissions) >= limit {
			retry := e.admissions[0].Add(time.Minute).Sub(now)
			if retry < 0 {
				retry = 0
			}
			return BrakeDecision{
				Allowed:         false,
				State:           BrakeHalfOpen,
				RateLimitPerMin: limit,
				RetryAfter:      retry,
				Reason:          "brake_half_open_rate_limited",
			}
		}
		e.admissions = append(e.admissions, now)
		return BrakeDecision{
			Allowed:         true,
			State:           BrakeHalfOpen,
			RateLimitPerMin: limit,
			Reason:          "brake_half_open_allowed",
		}
	default:
		return BrakeDecision{Allowed: true, State: BrakeClosed}
	}
}

// RecordOutcome updates the brake state after a run finishes.
// Person-work outcomes never trip or re-open the automatic background brake.
func (b *AutomaticRunBrake) RecordOutcome(workspaceID, provider string, isPersonWork bool, succeeded bool) {
	if isPersonWork {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.cfg.Now()
	e := b.entryLocked(workspaceID, provider)
	b.refreshStateLocked(e, now)

	if !succeeded {
		e.consecutiveFail++
		if e.state == BrakeHalfOpen || e.consecutiveFail >= b.cfg.FailureThreshold {
			e.state = BrakeOpen
			e.openedAt = now
			e.rampStep = 0
			e.stepSuccesses = 0
			e.admissions = nil
		}
		return
	}

	e.consecutiveFail = 0
	if e.state == BrakeHalfOpen {
		e.stepSuccesses++
		if e.stepSuccesses >= b.cfg.SuccessesPerStep {
			e.stepSuccesses = 0
			e.rampStep++
			if e.rampStep >= len(b.cfg.HalfOpenRamp) {
				e.state = BrakeClosed
				e.rampStep = 0
				e.admissions = nil
			}
		}
	}
}

// State returns the current brake state for (workspaceID, provider).
func (b *AutomaticRunBrake) State(workspaceID, provider string) BrakeState {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(workspaceID, provider)
	b.refreshStateLocked(e, b.cfg.Now())
	return e.state
}

// Reset manually restores (workspaceID, provider) to BrakeClosed.
func (b *AutomaticRunBrake) Reset(workspaceID, provider string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entryLocked(workspaceID, provider)
	e.state = BrakeClosed
	e.consecutiveFail = 0
	e.openedAt = time.Time{}
	e.rampStep = 0
	e.stepSuccesses = 0
	e.admissions = nil
}
