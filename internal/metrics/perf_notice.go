package metrics

import "time"

// F17-Δ10 #96: Slow-path performance notice evaluator.

type PerfNotice struct {
	Operation  string        `json:"operation"`
	Duration   time.Duration `json:"duration"`
	Threshold  time.Duration `json:"threshold"`
	Exceeded   bool          `json:"exceeded"`
}

func EvaluatePerfNotice(op string, d, threshold time.Duration) PerfNotice {
	return PerfNotice{Operation: op, Duration: d, Threshold: threshold, Exceeded: threshold > 0 && d > threshold}
}
