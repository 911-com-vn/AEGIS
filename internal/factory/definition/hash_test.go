package definition

import (
	"testing"
)

func TestHashDeterministicOrderAndLineEndings(t *testing.T) {
	a := File{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: demo\n"}
	b := File{Path: "workers/lead/worker.md", Content: "---\nworkerRole: foreman\n---\nLead prompt\n"}

	h1 := Hash([]File{a, b})
	h2 := Hash([]File{b, a})
	if h1 != h2 {
		t.Fatalf("hash depends on file order: %s != %s", h1, h2)
	}

	aCRLF := File{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\r\nname: demo\r\n"}
	bCR := File{Path: "workers/lead/worker.md", Content: "---\rworkerRole: foreman\r---\rLead prompt\r"}
	h3 := Hash([]File{bCR, aCRLF})
	if h1 != h3 {
		t.Fatalf("hash depends on line endings: %s != %s", h1, h3)
	}

	// Changing content changes hash.
	bMod := File{Path: "workers/lead/worker.md", Content: "---\nworkerRole: foreman\n---\nLead prompt modified\n"}
	h4 := Hash([]File{a, bMod})
	if h1 == h4 {
		t.Fatalf("expected different hash after content change, got %s", h1)
	}

	// Hash must be 64 lowercase hex characters.
	if len(h1) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %d (%q)", len(h1), h1)
	}
}
