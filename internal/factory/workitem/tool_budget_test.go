package workitem

import (
	"testing"

	"github.com/aegis/aegis/internal/decision"
)

func TestResolveToolCallBudgetMatrixAndClamps(t *testing.T) {
	cases := []struct {
		name     string
		in       ToolBudgetInput
		wantMax  int
		wantSoft int
	}{
		{
			name:     "security_scan large",
			in:       ToolBudgetInput{Profile: "readonly", Stage: "security_scan", Scope: decision.TaskScopeLarge},
			wantMax:  90,
			wantSoft: 76,
		},
		{
			name:     "security_scan small",
			in:       ToolBudgetInput{Profile: "readonly", Stage: "security_scan", Scope: decision.TaskScopeSmall},
			wantMax:  35,
			wantSoft: 29,
		},
		{
			name:     "review medium",
			in:       ToolBudgetInput{Profile: "readonly", Stage: "review", Scope: decision.TaskScopeMedium},
			wantMax:  50,
			wantSoft: 42,
		},
		{
			name:     "fix medium",
			in:       ToolBudgetInput{Profile: "coding", Stage: "fix", Scope: decision.TaskScopeMedium},
			wantMax:  150,
			wantSoft: 127,
		},
		{
			name:     "fix large",
			in:       ToolBudgetInput{Profile: "coding", Stage: "fix", Scope: decision.TaskScopeLarge},
			wantMax:  200,
			wantSoft: 170,
		},
		{
			name:     "explicit override clamped to readonly ceiling",
			in:       ToolBudgetInput{Profile: "readonly", Stage: "security_scan", Scope: decision.TaskScopeSmall, ExplicitMaxToolCalls: 999},
			wantMax:  HardCeilingReadonlyToolCap,
			wantSoft: 102,
		},
		{
			name:     "explicit override clamped to min",
			in:       ToolBudgetInput{Profile: "coding", Stage: "fix", Scope: decision.TaskScopeSmall, ExplicitMaxToolCalls: 3},
			wantMax:  MinToolCallBudget,
			wantSoft: 12,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveToolCallBudget(tc.in)
			if got.MaxToolCalls != tc.wantMax || got.SoftToolCalls != tc.wantSoft {
				t.Fatalf("got (%d, %d), want (%d, %d)", got.MaxToolCalls, got.SoftToolCalls, tc.wantMax, tc.wantSoft)
			}
		})
	}
}
