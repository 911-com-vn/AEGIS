package maintenance

import (
	"testing"
	"time"
)

func TestConfidence(t *testing.T) {
	now := time.Now()
	recent := now.Add(-24 * time.Hour)
	old := now.Add(-200 * 24 * time.Hour) // > 180 days

	cases := []struct {
		name        string
		recalled    int
		endorsed    int
		lastRecalled time.Time
		wantMin     float64
		wantMax     float64
	}{
		{"zero usage", 0, 0, recent, 0.0, 0.4},
		{"recalled only", 5, 0, recent, 0.2, 0.6},
		{"recalled+endorsed", 5, 3, recent, 0.4, 0.9},
		{"old recency", 5, 3, old, 0.1, 0.6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Confidence(tc.recalled, tc.endorsed, tc.lastRecalled, now)
			if got < tc.wantMin || got > tc.wantMax {
				t.Fatalf("Confidence(%d,%d) = %f, want in [%f,%f]",
					tc.recalled, tc.endorsed, got, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestConfidenceBounds(t *testing.T) {
	now := time.Now()
	// High usage + recent + high ratio should approach 1.
	got := Confidence(100, 100, now, now)
	if got > 1.0 {
		t.Fatalf("Confidence should not exceed 1, got %f", got)
	}
	// Zero usage + old should be low.
	low := Confidence(0, 0, now.Add(-365*24*time.Hour), now)
	if low > 0.4 {
		t.Fatalf("Confidence should be low for unused old record, got %f", low)
	}
}
