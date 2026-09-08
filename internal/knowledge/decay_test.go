package knowledge

import (
	"math"
	"testing"
	"time"
)

// DefaultDecayParams — spec §F10.4 defaults (lambda=0.005/day, mu=0.05/commit).
var DefaultDecayParams = DecayParams{Lambda: 0.005, Mu: 0.05}

func TestDecayAtZeroTime(t *testing.T) {
	got := Decay(1.0, 0, 0, DefaultDecayParams)
	if math.Abs(got-1.0) > 1e-9 {
		t.Errorf("at t=0: got %f want 1.0", got)
	}
}

func TestDecayAfterTenDaysNoCommits(t *testing.T) {
	got := Decay(1.0, 10*24*time.Hour, 0, DefaultDecayParams)
	// expected ≈ exp(-0.005 * 10) ≈ 0.9512
	want := math.Exp(-0.05) // ~0.9512
	if math.Abs(got-want) > 0.001 {
		t.Errorf("10d no commits: got %f want ~%f", got, want)
	}
}

func TestDecayEightyPercentOverThirtyDays(t *testing.T) {
	got := Decay(0.8, 30*24*time.Hour, 0, DefaultDecayParams)
	// expected ≈ 0.8 * exp(-0.15) ≈ 0.689
	want := 0.8 * math.Exp(-0.15)
	if math.Abs(got-want) > 0.01 {
		t.Errorf("30d: got %f want ~%f", got, want)
	}
}

func TestDecayCommitsAlsoDecay(t *testing.T) {
	got := Decay(1.0, 0, 10, DefaultDecayParams)
	want := math.Exp(-0.5) // ~0.6065
	if math.Abs(got-want) > 0.001 {
		t.Errorf("10 commits: got %f want ~%f", got, want)
	}
}

func TestDecayNegativeTimeIsNoop(t *testing.T) {
	// Negative time → input unchanged.
	got := Decay(0.7, -10*24*time.Hour, 0, DefaultDecayParams)
	if got != 0.7 {
		t.Errorf("negative time: got %f want 0.7", got)
	}
	// Negative confidence → input unchanged.
	got = Decay(-0.1, 0, 0, DefaultDecayParams)
	if got != -0.1 {
		t.Errorf("negative confidence: got %f want -0.1", got)
	}
}
