// Package maintenance provides knowledge-base lifecycle management
// (F12 D9): confidence scoring, prune/stale/promotion candidate scans.
package maintenance

import "time"

// Confidence computes a behavioural confidence score for a knowledge
// record from its recall/endorsement history and recency. The score
// compensates for weak embeddings by weighting real usage signals.
//
//   base    = min(1, recalled*0.1 + endorsed*0.3)   — usage volume
//   recency = max(0, 1 - days/180)                   — recency decay
//   ratio   = endorsed/recalled (0 when recalled==0)  — endorsement rate
//   score   = base*0.4 + recency*0.3 + ratio*0.3
func Confidence(recalled, endorsed int, lastRecalled time.Time, now time.Time) float64 {
	base := float64(recalled)*0.1 + float64(endorsed)*0.3
	if base > 1.0 {
		base = 1.0
	}
	days := now.Sub(lastRecalled).Hours() / 24
	recency := 1 - days/180
	if recency < 0 {
		recency = 0
	}
	ratio := 0.0
	if recalled > 0 {
		ratio = float64(endorsed) / float64(recalled)
	}
	return base*0.4 + recency*0.3 + ratio*0.3
}
