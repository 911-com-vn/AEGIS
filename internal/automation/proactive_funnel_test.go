package automation

import (
	"errors"
	"testing"
	"time"
)

func TestEvaluateProactiveFunnelFiveZeroTokenTiers(t *testing.T) {
	now := time.Date(2027, 1, 2, 14, 0, 0, 0, time.UTC)
	tracker := NewSourceBackoffTracker(3, 30*time.Minute, 4*time.Hour)

	// Tier 1: unchanged cursor -> 0-token skip.
	d1 := EvaluateProactiveFunnel(FunnelInput{
		SourceID:      "weekly-gardening",
		LastCursor:    "sha_abc",
		CurrentCursor: "sha_abc",
		Now:           now,
	})
	if d1.Proceed || d1.Tier != 1 || d1.SkipReason != "no_source_change" {
		t.Fatalf("tier 1 got %+v", d1)
	}

	// Tier 2: outside shift window (22:00-06:00 UTC) at 14:00 UTC -> skip.
	d2 := EvaluateProactiveFunnel(FunnelInput{
		SourceID:      "night-shift-queue",
		LastCursor:    "sha_old",
		CurrentCursor: "sha_new",
		Now:           now,
		Shift:         ShiftWindow{Enabled: true, StartHourUTC: 22, EndHourUTC: 6},
	})
	if d2.Proceed || d2.Tier != 2 || d2.SkipReason != "quiet_hours" {
		t.Fatalf("tier 2 got %+v", d2)
	}

	// Tier 3: WIP proposal cap reached -> skip.
	d3 := EvaluateProactiveFunnel(FunnelInput{
		SourceID:         "weekly-gardening",
		LastCursor:       "sha_old",
		CurrentCursor:    "sha_new",
		Now:              now,
		OpenProposals:    5,
		MaxOpenProposals: 5,
	})
	if d3.Proceed || d3.Tier != 3 || d3.SkipReason != "wip_cap_reached" {
		t.Fatalf("tier 3 got %+v", d3)
	}

	// Tier 4: 3 consecutive zero-finding scans trigger exponential backoff.
	tracker.RecordOutcome("src_a", 0, now)
	tracker.RecordOutcome("src_a", 0, now)
	st := tracker.RecordOutcome("src_a", 0, now)
	if st.ConsecutiveMisses != 3 || st.NextEligibleAt.Sub(now) != 30*time.Minute {
		t.Fatalf("unexpected 3-strike state: %+v", st)
	}
	d4 := EvaluateProactiveFunnel(FunnelInput{
		SourceID:      "src_a",
		LastCursor:    "sha_old",
		CurrentCursor: "sha_new",
		Now:           now.Add(10 * time.Minute),
		Backoff:       tracker,
	})
	if d4.Proceed || d4.Tier != 4 || d4.SkipReason != "backoff_3strike" {
		t.Fatalf("tier 4 got %+v", d4)
	}
	// A valid finding resets backoff immediately.
	tracker.RecordOutcome("src_a", 1, now.Add(31*time.Minute))

	// Tier 5: budget reserve denied -> skip.
	d5 := EvaluateProactiveFunnel(FunnelInput{
		SourceID:        "src_a",
		LastCursor:      "sha_old",
		CurrentCursor:   "sha_new",
		Now:             now.Add(32 * time.Minute),
		Backoff:         tracker,
		ReserveBudgetFn: func() error { return errors.New("budget exhausted") },
	})
	if d5.Proceed || d5.Tier != 5 || d5.SkipReason != "budget_reserve_denied" {
		t.Fatalf("tier 5 got %+v", d5)
	}

	// All 5 tiers pass -> Proceed=true.
	okDec := EvaluateProactiveFunnel(FunnelInput{
		SourceID:         "src_a",
		LastCursor:       "sha_old",
		CurrentCursor:    "sha_new",
		Now:              now.Add(32 * time.Minute),
		Shift:            ShiftWindow{Enabled: true, StartHourUTC: 8, EndHourUTC: 20},
		OpenProposals:    2,
		MaxOpenProposals: 5,
		Backoff:          tracker,
		ReserveBudgetFn:  func() error { return nil },
	})
	if !okDec.Proceed || okDec.Tier != 5 {
		t.Fatalf("expected Proceed=true, got %+v", okDec)
	}
}
