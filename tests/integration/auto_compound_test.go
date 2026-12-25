// tests/integration/auto_compound_test.go — F10 Task 3
// Truth table for the 3-condition auto-compound gate (arch §18.1).
package integration

import (
	"testing"

	"github.com/aegis/aegis/internal/knowledge"
)

func TestAutoCompoundTruthTable(t *testing.T) {
	cases := []struct {
		name string
		f    knowledge.Fact
		want bool
	}{
		{"all three met", knowledge.Fact{WorkspaceHits: 3, Confidence: 0.9, AgeDays: 5}, true},
		{"hits=2 only", knowledge.Fact{WorkspaceHits: 2, Confidence: 0.9, AgeDays: 5}, false},
		{"confidence=0.7 only", knowledge.Fact{WorkspaceHits: 3, Confidence: 0.7, AgeDays: 5}, false},
		{"age=8 only", knowledge.Fact{WorkspaceHits: 3, Confidence: 0.9, AgeDays: 8}, false},
		{"zero everything", knowledge.Fact{WorkspaceHits: 0, Confidence: 0, AgeDays: 0}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := knowledge.ShouldAutoCompound(tc.f); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}
