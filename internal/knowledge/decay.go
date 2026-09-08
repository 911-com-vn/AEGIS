// Package knowledge (decay.go) — F10 confidence decay (arch §19.3,
// spec §F10.4). Pure function: no I/O, no time.Now, fully
// deterministic so tests assert exact values with tolerance.
package knowledge

import (
	"math"
	"time"
)

// DecayParams holds the decay coefficients per spec §F10.4.
type DecayParams struct {
	Lambda float64 // per-day exponential decay
	Mu     float64 // per-commit exponential decay
}

// Decay applies arch §19.3:
//
//	confidence *= exp(-lambda * days) * exp(-mu * commits)
//
// Negative time or negative confidence is a no-op (defensive — the
// caller passed a malformed input, decay is one-directional).
// Result is NOT clamped; the caller decides semantics.
func Decay(confidence float64, timeSince time.Duration, commitsSince int, p DecayParams) float64 {
	if confidence < 0 || timeSince < 0 {
		return confidence
	}
	days := timeSince.Hours() / 24
	factor := math.Exp(-p.Lambda*days) * math.Exp(-p.Mu*float64(commitsSince))
	return confidence * factor
}
