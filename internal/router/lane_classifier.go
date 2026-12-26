// Package router classifies dispatch requests into lanes.
package router

import (
	_ "embed"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Lane identifies a worker queue priority.
type Lane string

const (
	LaneFast Lane = "fast"
	LaneOps  Lane = "ops"
	LaneSlow Lane = "slow"
)

// LaneKeywordSet is the per-lane keyword set used by ClassifyLane. Fast has
// none: it is the lane for prompts that match nothing else.
type LaneKeywordSet struct {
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

// LaneKeywordsFn returns the default embedded keyword set.
func LaneKeywordsFn() LaneKeywordSet { return LoadLaneKeywords() }

// LaneKeywords is an alias for test callsite brevity.
func LaneKeywords() LaneKeywordSet { return LoadLaneKeywords() }

// ClassifyLane picks the lane of a prompt (spec §7.1). One keyword decides:
// scoring by the share of the list that matched needed most of the list in
// one prompt, so every real prompt fell back to Fast. Slow goes first, so a
// prompt that also mentions code work is never put in a lighter lane.
func ClassifyLane(prompt string, kw LaneKeywordSet) Lane {
	lower := strings.ToLower(prompt)
	switch {
	case matchesAny(lower, kw.Slow):
		return LaneSlow
	case matchesAny(lower, kw.Ops):
		return LaneOps
	}
	return LaneFast
}

func matchesAny(lower string, keywords []string) bool {
	for _, kw := range keywords {
		if containsWord(lower, strings.ToLower(strings.TrimPrefix(kw, "*"))) {
			return true
		}
	}
	return false
}

// containsWord reports whether word occurs in s without a letter or digit
// running on from either end. An end of word that is punctuation ("src/",
// ".go") needs no boundary there.
func containsWord(s, word string) bool {
	if word == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(word)
	last, _ := utf8.DecodeLastRuneInString(word)
	for from := 0; ; {
		i := strings.Index(s[from:], word)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(word)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if !(isWordRune(first) && isWordRune(before)) && !(isWordRune(last) && isWordRune(after)) {
			return true
		}
		from = end
	}
}

func isWordRune(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
