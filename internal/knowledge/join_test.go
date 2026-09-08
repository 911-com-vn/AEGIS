package knowledge

import (
	"strings"
	"testing"
)

func TestJoinGroundingEmpty(t *testing.T) {
	if got := JoinGrounding(nil); got != "" {
		t.Fatalf("nil: %q", got)
	}
	if got := JoinGrounding([]Snippet{}); got != "" {
		t.Fatalf("empty: %q", got)
	}
}

func TestJoinGroundingTwoSnippets(t *testing.T) {
	got := JoinGrounding([]Snippet{
		{Text: "alpha"},
		{Text: "beta"},
	})
	want := "alpha\n---\nbeta"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if strings.Contains(got, "<aegis-context>") {
		t.Fatal("must not wrap with aegis-context")
	}
}
