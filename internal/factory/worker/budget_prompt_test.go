package worker

import (
	"strings"
	"testing"
)

func TestComposePromptInjectsExecutionBudgetWhenPresent(t *testing.T) {
	p, _, err := ComposePrompt(ComposeInput{
		Instructions: "You are an implementation worker.",
		StagePrompt:  "Fix billing types.",
		Budget: &ExecutionBudget{
			StageTimeoutMinutes: 90,
			MaxAddedLines:       1500,
			ForbiddenPaths:      []string{"db/migrations/**", ".env*"},
			Attempt:             1,
			MaxEntries:          3,
			HasHarnessVerify:    true,
		},
	})
	if err != nil {
		t.Fatalf("ComposePrompt: %v", err)
	}
	for _, want := range []string{
		"## Execution Budget & Boundaries",
		"Time budget: 90 min (attempt 1/3)",
		"at most 1500 added lines (insertions)",
		"db/migrations/**, .env*",
		"Verification runs independently",
		"NOTES.md",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("expected %q in composed prompt:\n%s", want, p)
		}
	}
}
