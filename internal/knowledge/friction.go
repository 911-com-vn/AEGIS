// Package knowledge (friction.go) — F12 D1 friction-based knowledge
// capture. Pure functions; no I/O. The Daemon's F7 hook publishes
// `aegis.v1.<ws>.run.friction` events; the Knowledge capture gate
// consumes them.
package knowledge

// FrictionSignal is the per-run accumulation of human-intervention
// events captured by the F7 hook layer.
type FrictionSignal struct {
	Interruptions int `json:"interruptions"`
	Corrections   int `json:"corrections"`
	DeniedTools   int `json:"denied_tools"`
	FailedRetries int `json:"failed_retries"`
}

// Per-signal weights, deliberately BELOW the default threshold so no
// single signal can fire capture alone.
const (
	weightInterruption = 0.25
	weightCorrection   = 0.20
	weightDeniedTool   = 0.30
	frictionCap        = 2.0
)

// retryPoints maps failed-tool retries onto a gradient rather than a
// linear weight: 2 retries is noise, a long retry storm is a real
// signal. Mirrors TeamAI's CONTRIBUTE_TOOLERROR_TIERS.
func retryPoints(n int) float64 {
	switch {
	case n >= 10:
		return 0.50
	case n >= 5:
		return 0.30
	case n >= 3:
		return 0.15
	default:
		return 0
	}
}

// FrictionScore returns a capped-but-not-normalised score. Saturating
// at 1.0 would make "hit one snag" and "fought this all afternoon"
// indistinguishable, which is precisely the discrimination auto-compound
// needs (F12 D1 design rationale).
func FrictionScore(s FrictionSignal) float64 {
	total := float64(s.Interruptions)*weightInterruption +
		float64(s.Corrections)*weightCorrection +
		float64(s.DeniedTools)*weightDeniedTool +
		retryPoints(s.FailedRetries)
	if total > frictionCap {
		total = frictionCap
	}
	return total
}

// GapSignal is the per-run retrieval quality (F12 D8). The Guarded
// Retrieve records one of these per call; ShouldCapture consumes
// the combined FrictionScore + GapAdjustment.
type GapSignal struct {
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	TopScore  float64 `json:"top_score"`
	Succeeded bool    `json:"succeeded"`
}

const (
	gapAllMissBonus      = 0.35
	gapLowScoreBonus     = 0.15
	gapLowScoreCutoff    = 0.45
	gapSuccessDownweight = 0.20
)

// GapAdjustment converts retrieval quality into a capture-score delta.
// All-miss → big bonus (the KB has a hole here). Weak hit → small
// bonus. Success with at least one hit → downweight (the run was
// solved using existing knowledge).
func GapAdjustment(g GapSignal) float64 {
	if g.Hits+g.Misses == 0 {
		return 0
	}
	adj := 0.0
	switch {
	case g.Hits == 0:
		adj += gapAllMissBonus
	case g.TopScore < gapLowScoreCutoff:
		adj += gapLowScoreBonus
	}
	if g.Succeeded && g.Hits > 0 {
		adj -= gapSuccessDownweight
	}
	return adj
}

// ShouldCapture is the F12 capture gate. True when the combined
// friction + gap signal meets threshold (default 0.4). The default
// threshold comes from F12 D1's calibration table; production can
// override via AEGIS_KNOWLEDGE_FRICTION_THRESHOLD.
func ShouldCapture(s FrictionSignal, g GapSignal, threshold float64) bool {
	return FrictionScore(s)+GapAdjustment(g) >= threshold
}
