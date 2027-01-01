package worker

import (
	"strings"
	"testing"
)

func TestDedupeGroundingAgainstPrefix_RemovesDuplicateParagraphs(t *testing.T) {
	dup := "Always run go test -race before opening a pull request in AEGIS."
	unique := "PostgreSQL migration prefixes must never duplicate shipped 0005-0082 files."
	prompt, _, err := composePrompt(ComposeInput{
		Instructions: "You are a worker.\n\n" + dup,
		StagePrompt:  "Fix bug in router.",
		Grounding:    dup + "\n\n" + unique,
	})
	if err != nil {
		t.Fatalf("composePrompt error: %v", err)
	}
	if strings.Count(prompt, dup) != 1 {
		t.Fatalf("expected duplicate grounding paragraph to appear once, got %d", strings.Count(prompt, dup))
	}
	if !strings.Contains(prompt, unique) {
		t.Fatalf("expected unique grounding paragraph to be retained")
	}
}
