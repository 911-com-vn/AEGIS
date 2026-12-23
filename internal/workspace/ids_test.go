package workspace

import (
	"strings"
	"testing"
)

func TestNewIDFormatAndUniqueness(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewID("wtbl_")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(id, "wtbl_") || len(id) != 5+26 {
			t.Fatalf("bad id %q", id)
		}
		for _, r := range id[5:] {
			if !strings.ContainsRune(crockford, r) {
				t.Fatalf("non-crockford char %q in %q", r, id)
			}
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}
