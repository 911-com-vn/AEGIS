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
		{"all three met", knowledge.Fact{3, 0.9, 5}, true},
		{"hits=2 only", knowledge.Fact{2, 0.9, 5}, false},
		{"confidence=0.7 only", knowledge.Fact{3, 0.7, 5}, false},
		{"age=8 only", knowledge.Fact{3, 0.9, 8}, false},
		{"zero everything", knowledge.Fact{0, 0, 0}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := knowledge.ShouldAutoCompound(tc.f); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}
