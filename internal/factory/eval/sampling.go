package eval

import (
	"hash/fnv"
	"math"
)

// SamplingBucket returns FNV1a64(factory_id|scorer_slug|subject_id) mod 10000.
// Deterministic so tick/retry/replay always agree (F18 §5.1.4).
func SamplingBucket(factoryID, scorerSlug, subjectID string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(factoryID + "|" + scorerSlug + "|" + subjectID))
	return h.Sum64() % 10000
}

// Sampled reports whether a run is selected by samplingRate (0..100, default 100).
// rate <= 0 disables automatic scoring; rate >= 100 always samples.
func Sampled(factoryID, scorerSlug, subjectID string, rate float64) bool {
	if math.IsNaN(rate) || rate <= 0 {
		return false
	}
	if rate >= 100 {
		return true
	}
	return SamplingBucket(factoryID, scorerSlug, subjectID) < uint64(math.Round(rate*100))
}
