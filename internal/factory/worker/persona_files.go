package worker

import (
	"os"
	"path/filepath"
	"strings"
)

// F17-Δ8 #71: Human-readable Markdown persona & memory files (SOUL.md, MEMORY.md)
// adapted from Orca `bot-soul.ts`.

const MaxPersonaFileBytes = 64 * 1024

type PersonaFiles struct {
	Soul   string `json:"soul,omitempty"`
	Memory string `json:"memory,omitempty"`
}

func LoadPersonaFiles(dir string) PersonaFiles {
	return PersonaFiles{
		Soul:   readBoundedText(filepath.Join(dir, "SOUL.md"), MaxPersonaFileBytes),
		Memory: readBoundedText(filepath.Join(dir, "MEMORY.md"), MaxPersonaFileBytes),
	}
}

func readBoundedText(p string, maxBytes int) string {
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if len(raw) > maxBytes {
		raw = raw[:maxBytes]
	}
	return strings.TrimSpace(string(raw))
}
