package knowledge

import (
	"strings"
	"testing"
)

func TestJoinGroundingWithSources(t *testing.T) {
	snippets := []Snippet{{Text: "fact one"}, {Text: "fact two"}}
	refs := []CodeRef{
		{Path: "internal/router/http_router.go", Line: 89, Kind: "REFERENCES"},
		{Path: "internal/knowledge/join.go"},
	}
	got := JoinGroundingWithSources(snippets, refs)
	if !strings.Contains(got, "fact one") || !strings.Contains(got, "fact two") {
		t.Fatalf("grounding body missing: %q", got)
	}
	if !strings.Contains(got, "Sources:") {
		t.Fatalf("Sources section missing: %q", got)
	}
	if !strings.Contains(got, "- internal/router/http_router.go:89 (REFERENCES)") {
		t.Fatalf("ref with line/kind missing: %q", got)
	}
	if !strings.Contains(got, "- internal/knowledge/join.go") {
		t.Fatalf("ref without line/kind missing: %q", got)
	}
}

func TestJoinGroundingWithSourcesNoRefs(t *testing.T) {
	snippets := []Snippet{{Text: "fact"}}
	got := JoinGroundingWithSources(snippets, nil)
	if strings.Contains(got, "Sources:") {
		t.Fatalf("Sources section should be omitted when no refs: %q", got)
	}
	if !strings.Contains(got, "fact") {
		t.Fatalf("grounding body missing: %q", got)
	}
}

func TestNoopCodegraph(t *testing.T) {
	refs, err := (NoopCodegraph{}).Resolve(nil, RetrieveQuery{})
	if err != nil || len(refs) != 0 {
		t.Fatalf("NoopCodegraph should return nil refs, got %v, %v", refs, err)
	}
}
