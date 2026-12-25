package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPromptInjectsPersonaBlockAndComputesCategories(t *testing.T) {
	dir := t.TempDir()
	wDir := filepath.Join(dir, "coder")
	if err := os.MkdirAll(wDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wDir, "SOUL.md"), []byte("Be concise and precise."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wDir, "MEMORY.md"), []byte("- Prefer table-driven tests"), 0o600); err != nil {
		t.Fatal(err)
	}

	SetPersonaDir(dir)
	defer SetPersonaDir("")

	prompt, _, err := ComposePrompt(ComposeInput{
		Instructions: "You are the coder worker.",
		StagePrompt:  "Implement feature X.",
	})
	if err != nil {
		t.Fatalf("ComposePrompt: %v", err)
	}
	if !strings.Contains(prompt, "Be concise and precise.") || !strings.Contains(prompt, "Prefer table-driven tests") {
		t.Fatalf("expected SOUL.md & MEMORY.md persona blocks in prompt, got:\n%s", prompt)
	}
	cats := LastPromptContextCategories()
	if cats.System == 0 || cats.Messages == 0 || cats.Total() == 0 {
		t.Fatalf("expected non-zero ContextCategories breakdown, got %+v", cats)
	}
}
