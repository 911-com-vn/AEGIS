package knowledge

import (
	"math"
	"testing"
)

// F12 D1 calibration table from the design supplement. Each row
// verifies a single signal does NOT cross the default 0.4 threshold
// on its own (no single signal fires capture), and combinations of
// two signals do.
func TestFrictionScore(t *testing.T) {
	cases := []struct {
		name  string
		input FrictionSignal
		want  float64
	}{
		{"one interruption alone", FrictionSignal{Interruptions: 1}, 0.25},
		{"two interruptions", FrictionSignal{Interruptions: 2}, 0.50},
		{"one denied tool alone", FrictionSignal{DeniedTools: 1}, 0.30},
		{"1 interruption + 1 correction", FrictionSignal{Interruptions: 1, Corrections: 1}, 0.45},
		{"3 failed retries (tier 1)", FrictionSignal{FailedRetries: 3}, 0.15},
		{"5 failed retries (tier 2)", FrictionSignal{FailedRetries: 5}, 0.30},
		{"10 failed retries (tier 3)", FrictionSignal{FailedRetries: 10}, 0.50},
		{"all signals saturate at 2.0", FrictionSignal{Interruptions: 99, Corrections: 99, DeniedTools: 99, FailedRetries: 99}, 2.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FrictionScore(tc.input)
			if math.Abs(got-tc.want) > 0.01 {
				t.Errorf("FrictionScore = %f, want %f", got, tc.want)
			}
		})
	}
}

func TestGapAdjustment(t *testing.T) {
	cases := []struct {
		name  string
		input GapSignal
		want  float64
	}{
		{"no retrieval", GapSignal{}, 0},
		{"all-miss (KB hole)", GapSignal{Hits: 0, Misses: 1}, 0.35},
		{"weak hit (low top score)", GapSignal{Hits: 1, TopScore: 0.3}, 0.15},
		{"strong hit", GapSignal{Hits: 1, TopScore: 0.8}, 0},
		{"solved with hits → downweight", GapSignal{Hits: 1, TopScore: 0.8, Succeeded: true}, -0.20},
		{"solved no hits → no penalty", GapSignal{Hits: 0, Misses: 1, Succeeded: true}, 0.35},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := GapAdjustment(tc.input)
			if math.Abs(got-tc.want) > 0.01 {
				t.Errorf("GapAdjustment = %f, want %f", got, tc.want)
			}
		})
	}
}

func TestShouldCapture(t *testing.T) {
	// Smooth run: 0 friction + no retrieval = no capture.
	if ShouldCapture(FrictionSignal{}, GapSignal{}, 0.4) {
		t.Error("smooth run should NOT capture")
	}
	// 1 interruption alone: 0.25 < 0.4 → no capture.
	if ShouldCapture(FrictionSignal{Interruptions: 1}, GapSignal{}, 0.4) {
		t.Error("1 interruption alone should NOT capture")
	}
	// 1 denied tool + 1 correction: 0.30 + 0.20 = 0.50 ≥ 0.4 → capture.
	if !ShouldCapture(FrictionSignal{DeniedTools: 1, Corrections: 1}, GapSignal{}, 0.4) {
		t.Error("denied+correction should capture")
	}
	// All-miss KB hole: friction 0 + gap 0.35 = 0.35 < 0.4 → no capture.
	if ShouldCapture(FrictionSignal{}, GapSignal{Hits: 0, Misses: 1}, 0.4) {
		t.Error("all-miss alone below threshold; expected no capture")
	}
	// All-miss + 1 interruption: 0.35 + 0.25 = 0.60 ≥ 0.4 → capture.
	if !ShouldCapture(FrictionSignal{Interruptions: 1}, GapSignal{Hits: 0, Misses: 1}, 0.4) {
		t.Error("all-miss + interruption should capture")
	}
	// Custom threshold: 2.5 = even the saturated score (2.0) + max
	// gap (0.35) cannot fire capture.
	if ShouldCapture(FrictionSignal{Interruptions: 99, Corrections: 99, DeniedTools: 99, FailedRetries: 99}, GapSignal{Hits: 0, Misses: 99}, 2.5) {
		t.Error("threshold 2.5 should reject; saturated score + max gap = 2.35")
	}
}
