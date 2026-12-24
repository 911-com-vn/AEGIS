package worker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPersonaFiles(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "SOUL.md"), []byte("be thorough"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("- uses Go"), 0o600)
	p := LoadPersonaFiles(dir)
	if p.Soul != "be thorough" || p.Memory != "- uses Go" {
		t.Fatalf("unexpected persona: %+v", p)
	}
}
