package gateway

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/router"
)

func TestClassifyLaneFast(t *testing.T) {
	keywords := router.LaneKeywords()
	// Fractional scoring with the spec threshold requires a high-match fixture
	// for non-fallback lanes. Leave one keyword out so this also exercises the
	// threshold without relying on a binary any-hit score.
	opsPrompt := "Xuất báo cáo " + strings.Join(keywords.Ops[:len(keywords.Ops)-1], " ")
	slowPrompt := "Fix the bug in src/Modules/Crm/SalesRepPerformance.cs " + strings.Join(keywords.Slow[:len(keywords.Slow)-1], " ")
	tests := []struct {
		name   string
		prompt string
		want   router.Lane // expected lane
	}{
		{"greeting", "Hello, what is AEGIS?", router.LaneFast},
		{"explain", "Explain how the gateway dispatches runs.", router.LaneFast},
		{"lookup", "Find the ticket for issue #1234.", router.LaneFast},
		{"ops report", opsPrompt, router.LaneOps},
		{"ops sql", "Generate SQL query for " + opsPrompt, router.LaneOps},
		{"slow code", slowPrompt, router.LaneSlow},
		{"slow pr", "Open a PR for the authentication bypass in the API. " + strings.Join(keywords.Slow[:len(keywords.Slow)-1], " "), router.LaneSlow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := router.ClassifyLane(tt.prompt, keywords)
			if got != tt.want {
				t.Errorf("ClassifyLane(%q): got %q want %q", tt.prompt, got, tt.want)
			}
		})
	}
}

func TestClassifyLaneFallback(t *testing.T) {
	// A prompt with no keyword match falls back to Fast lane (per spec §7.1).
	got := router.ClassifyLane("a poem about nothing in particular", router.LaneKeywords())
	if got != router.LaneFast {
		t.Errorf("fallback: got %q want %q", got, router.LaneFast)
	}
}

func TestClassifyLaneScore(t *testing.T) {
	keywords := router.LaneKeywords()
	// Match all but one Ops keyword: the result must be a fractional high score,
	// not the old binary 1.0 score.
	prompt := strings.Join(keywords.Ops[:len(keywords.Ops)-1], " ")
	score := router.MatchScore(prompt, keywords.Ops)
	if score < 0.78 {
		t.Errorf("score: got %f want >= 0.78", score)
	}
	if score >= 1.0 {
		t.Errorf("score: got %f want a fractional value below 1", score)
	}
	// Empty keyword set returns 0
	if router.MatchScore("anything", nil) != 0 {
		t.Error("nil keyword set should score 0")
	}
}
