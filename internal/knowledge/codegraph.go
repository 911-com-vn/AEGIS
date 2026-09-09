package knowledge

import (
	"context"
	"fmt"
	"strings"
)

// CodeRef is one precise source reference for a grounding hit, mirroring
// TeamAI's "Sources:" line so an agent starts from the right file instead
// of re-exploring the repo.
type CodeRef struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind,omitempty"` // DEPENDS_ON | REFERENCES | IMPLEMENTS
}

// CodegraphProvider resolves a query to precise source references.
// Implemented by a GitNexus-backed adapter and a Noop for dev. F12
// reuses the existing GitNexus index (no new tree-sitter toolchain).
type CodegraphProvider interface {
	Resolve(ctx context.Context, q RetrieveQuery) ([]CodeRef, error)
}

// NoopCodegraph returns no refs; JoinGroundingWithSources then omits the
// Sources: section (N3 fail-open for auxiliary).
type NoopCodegraph struct{}

func (NoopCodegraph) Resolve(context.Context, RetrieveQuery) ([]CodeRef, error) {
	return nil, nil
}

// JoinGroundingWithSources joins the grounding snippets and appends a
// "Sources:" section listing the code references when any are returned.
func JoinGroundingWithSources(snippets []Snippet, refs []CodeRef) string {
	body := JoinGrounding(snippets)
	if len(refs) == 0 {
		return body
	}
	var sb strings.Builder
	if body != "" {
		sb.WriteString(body)
		sb.WriteString("\n---\n")
	}
	sb.WriteString("Sources:\n")
	for _, r := range refs {
		line := ""
		if r.Line > 0 {
			line = fmt.Sprintf(":%d", r.Line)
		}
		kind := ""
		if r.Kind != "" {
			kind = " (" + r.Kind + ")"
		}
		sb.WriteString("- " + r.Path + line + kind + "\n")
	}
	return sb.String()
}
