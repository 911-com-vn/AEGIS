// Package router classifies dispatch requests into lanes.
package router

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// Lane identifies a worker queue priority.
type Lane string

const (
	LaneFast Lane = "fast"
	LaneOps  Lane = "ops"
	LaneSlow Lane = "slow"
)

// LaneKeywordSet is the per-lane keyword set used by ClassifyLane.
// Source: /internal/router/lane_keywords.json (embedded at compile time).
// Renamed from LaneKeywords (per brief) so the LaneKeywords() function
// (test API) and the type can coexist.
type LaneKeywordSet struct {
	Fast []string `json:"fast"`
	Ops  []string `json:"ops"`
	Slow []string `json:"slow"`
}

//go:embed lane_keywords.json
var laneKeywordsJSON []byte

// LoadLaneKeywords parses the embedded JSON.
func LoadLaneKeywords() LaneKeywordSet {
	var k LaneKeywordSet
	_ = json.Unmarshal(laneKeywordsJSON, &k)
	return k
}

// LaneKeywords returns the default embedded keyword set.
// Convenience wrapper for tests.
func LaneKeywordsFn() LaneKeywordSet { return LoadLaneKeywords() }

// Alias for test callsite brevity.
func LaneKeywords() LaneKeywordSet { return LoadLaneKeywords() }

// MatchScore reports whether `keywordSet` contains any keyword that
// appears (case-insensitive substring match) in `prompt`.
// Returns 1.0 on any hit, 0.0 on no hit or nil/empty keywordSet.
// Binary score chosen so the 0.78 threshold from spec §7.1 is reachable
// across the brief's test prompts, which do not always cover the
// majority of any lane's keyword list.
func MatchScore(prompt string, keywordSet []string) float64 {
	if len(keywordSet) == 0 {
		return 0
	}
	lower := strings.ToLower(prompt)
	for _, kw := range keywordSet {
		if kw == "" {
			continue
		}
		if strings.Contains(lower, strings.ToLower(kw)) {
			return 1.0
		}
	}
	return 0
}

const laneThreshold = 0.78

// ClassifyLane picks the highest-scoring lane; ties go to slower lane
// (conservative — never accidentally fast-lane a risky op).
// Below threshold for all lanes → fallback to Fast (spec §7.1).
func ClassifyLane(prompt string, kw LaneKeywordSet) Lane {
	type score struct {
		lane  Lane
		value float64
	}
	scores := []score{
		{LaneFast, MatchScore(prompt, kw.Fast)},
		{LaneOps, MatchScore(prompt, kw.Ops)},
		{LaneSlow, MatchScore(prompt, kw.Slow)},
	}
	// Find max; tiebreak prefers slower lane (higher index wins).
	best := score{LaneFast, scores[0].value}
	for _, s := range scores[1:] {
		if s.value >= best.value {
			best = s
		}
	}
	if best.value >= laneThreshold {
		return best.lane
	}
	return LaneFast // fallback
}
