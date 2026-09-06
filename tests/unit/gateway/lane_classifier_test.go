package gateway

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/router"
)

func TestClassifyLaneFast(t *testing.T) {
	tests := []struct {
		name   string
		prompt string
		want   router.Lane // expected lane
	}{
		{"greeting", "Hello, what is AEGIS?", router.LaneFast},
		{"explain", "Explain how the gateway dispatches runs.", router.LaneFast},
		{"lookup", "Find the ticket for issue #1234.", router.LaneFast},
		{"ops report", "Xuất báo cáo chấm công tháng 8/2026 chi nhánh HCM", router.LaneOps},
		{"ops sql", "Generate SQL query for monthly revenue by region.", router.LaneOps},
		{"slow code", "Fix the bug in src/Modules/Crm/SalesRepPerformance.cs", router.LaneSlow},
		{"slow pr", "Open a PR for the authentication bypass in the API.", router.LaneSlow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := router.ClassifyLane(tt.prompt, router.LaneKeywords())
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
	// Verify the score helper returns >= 0.78 for clear matches.
	score := router.MatchScore("Xuất báo cáo", router.LaneKeywords().Ops)
	if score < 0.78 {
		t.Errorf("score: got %f want >= 0.78", score)
	}
	// Empty keyword set returns 0
	if router.MatchScore("anything", nil) != 0 {
		t.Error("nil keyword set should score 0")
	}
}

// Helper to make test failure messages useful.
func init() {
	_ = strings.HasPrefix // suppress unused import
}
