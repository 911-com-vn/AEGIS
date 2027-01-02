package automation

import (
	"sync"
	"time"
)

// ShiftWindow defines an allowed active hour window [StartHourUTC, EndHourUTC)
// (supports wrap-around overnight windows such as 22 -> 6).
type ShiftWindow struct {
	Enabled      bool
	StartHourUTC int
	EndHourUTC   int
}

// Allows reports whether t (UTC) falls inside the configured shift window.
func (w ShiftWindow) Allows(t time.Time) bool {
	if !w.Enabled {
		return true
	}
	h := t.UTC().Hour()
	if w.StartHourUTC == w.EndHourUTC {
		return true
	}
	if w.StartHourUTC < w.EndHourUTC {
		return h >= w.StartHourUTC && h < w.EndHourUTC
	}
	// Overnight wrap-around window (e.g. 22:00 -> 06:00 UTC).
	return h >= w.StartHourUTC || h < w.EndHourUTC
}

// BackoffState tracks consecutive zero-finding scans for a proactive source
// (3-strike exponential backoff, OpenBot OB-13 clean-room / M1.4).
type BackoffState struct {
	ConsecutiveMisses int
	NextEligibleAt    time.Time
}

// SourceBackoffTracker maintains per-source 3-strike exponential backoff state.
type SourceBackoffTracker struct {
	mu           sync.Mutex
	baseCooldown time.Duration
	maxCooldown  time.Duration
	strikes      int
	bySource     map[string]BackoffState
}

// NewSourceBackoffTracker creates a tracker with default 3-strike threshold,
// 30m base cooldown, and 24h max cooldown when zero values are passed.
func NewSourceBackoffTracker(strikes int, baseCooldown, maxCooldown time.Duration) *SourceBackoffTracker {
	if strikes <= 0 {
		strikes = 3
	}
	if baseCooldown <= 0 {
		baseCooldown = 30 * time.Minute
	}
	if maxCooldown <= 0 {
		maxCooldown = 24 * time.Hour
	}
	return &SourceBackoffTracker{
		baseCooldown: baseCooldown,
		maxCooldown:  maxCooldown,
		strikes:      strikes,
		bySource:     make(map[string]BackoffState),
	}
}

// RecordOutcome updates strike count for sourceID: validFindings > 0 resets
// backoff immediately; validFindings == 0 increments strikes and schedules
// exponential backoff once ConsecutiveMisses >= strikes.
func (t *SourceBackoffTracker) RecordOutcome(sourceID string, validFindings int, now time.Time) BackoffState {
	t.mu.Lock()
	defer t.mu.Unlock()
	if validFindings > 0 {
		delete(t.bySource, sourceID)
		return BackoffState{}
	}
	st := t.bySource[sourceID]
	st.ConsecutiveMisses++
	if st.ConsecutiveMisses >= t.strikes {
		shift := st.ConsecutiveMisses - t.strikes
		if shift > 10 {
			shift = 10
		}
		cd := t.baseCooldown << shift
		if cd > t.maxCooldown || cd <= 0 {
			cd = t.maxCooldown
		}
		st.NextEligibleAt = now.UTC().Add(cd)
	}
	t.bySource[sourceID] = st
	return st
}

// IsCoolingDown reports whether sourceID is currently suppressed by 3-strike backoff.
func (t *SourceBackoffTracker) IsCoolingDown(sourceID string, now time.Time) (bool, BackoffState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.bySource[sourceID]
	if !ok || st.NextEligibleAt.IsZero() {
		return false, st
	}
	return now.UTC().Before(st.NextEligibleAt), st
}

// FunnelInput carries all zero-token preflight signals evaluated before
// spawning an LLM session for a proactive routine.
type FunnelInput struct {
	SourceID         string
	LastCursor       string
	CurrentCursor    string
	Now              time.Time
	Shift            ShiftWindow
	OpenProposals    int
	MaxOpenProposals int
	Backoff          *SourceBackoffTracker
	ReserveBudgetFn  func() error
}

// FunnelDecision records whether the proactive routine may launch an LLM run
// or which of the 5 zero-token tiers short-circuited it.
type FunnelDecision struct {
	Proceed    bool
	Tier       int
	SkipReason string
}

// EvaluateProactiveFunnel runs the 5-tier 0-token gate (M1.4 / 911-695):
//  1. Source SHA/cursor change check
//  2. ShiftWindow / quiet-hours check
//  3. Open WIP proposal cap check
//  4. 3-strike exponential source backoff check
//  5. Budget reservation check
func EvaluateProactiveFunnel(in FunnelInput) FunnelDecision {
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	// Tier 1: Real source SHA/cursor delta.
	if in.CurrentCursor == "" || in.CurrentCursor == in.LastCursor {
		return FunnelDecision{Proceed: false, Tier: 1, SkipReason: "no_source_change"}
	}
	// Tier 2: Shift window / quiet hours.
	if !in.Shift.Allows(now) {
		return FunnelDecision{Proceed: false, Tier: 2, SkipReason: "quiet_hours"}
	}
	// Tier 3: WIP proposal cap.
	if in.MaxOpenProposals > 0 && in.OpenProposals >= in.MaxOpenProposals {
		return FunnelDecision{Proceed: false, Tier: 3, SkipReason: "wip_cap_reached"}
	}
	// Tier 4: 3-strike exponential backoff.
	if in.Backoff != nil {
		if cooling, _ := in.Backoff.IsCoolingDown(in.SourceID, now); cooling {
			return FunnelDecision{Proceed: false, Tier: 4, SkipReason: "backoff_3strike"}
		}
	}
	// Tier 5: Proactive budget reservation.
	if in.ReserveBudgetFn != nil {
		if err := in.ReserveBudgetFn(); err != nil {
			return FunnelDecision{Proceed: false, Tier: 5, SkipReason: "budget_reserve_denied"}
		}
	}
	return FunnelDecision{Proceed: true, Tier: 5, SkipReason: ""}
}
