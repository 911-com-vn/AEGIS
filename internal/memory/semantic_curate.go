package memory

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

// SemanticCurationResult holds non-exact duplicate merge pairs ([keepID, dupID])
// and IDs of entries flagged as contradicting an older approved/locked entry.
// Designed to run OUTSIDE Postgres transactions so row locks are never held
// across outbound Decision 2 calls.
type SemanticCurationResult struct {
	MergePairs     [][2]string
	Contradictions []string
}

// FindSemanticDuplicates compares active entries sharing the same scope & kind
// via Google Gemini Decision 2 (~170ms batch) to catch paraphrased duplicates
// and contradictions missed by exact-text memory.Same().
func FindSemanticDuplicates(ctx context.Context, cli *decision.Client, sovereign bool, entries []MemoryEntry) SemanticCurationResult {
	var out SemanticCurationResult
	if cli == nil || !cli.Enabled() || sovereign || len(entries) < 2 {
		return out
	}
	type groupKey struct{ ws, scopeKind, scopeID, kind string }
	groups := map[groupKey][]MemoryEntry{}
	for _, e := range entries {
		if e.Archived || strings.TrimSpace(e.Content) == "" {
			continue
		}
		k := groupKey{e.WorkspaceID, e.ScopeKind, e.ScopeID, e.Kind}
		groups[k] = append(groups[k], e)
	}
	var pairs []decision.SemanticPair
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		for i := 0; i < len(g) && len(pairs) < 100; i++ {
			for j := i + 1; j < len(g) && len(pairs) < 100; j++ {
				if Same(g[i].Content) == Same(g[j].Content) {
					continue // already handled by deterministic Curate()
				}
				if g[j].Locked {
					continue // locked entries are never auto-merged away
				}
				pairs = append(pairs, decision.SemanticPair{
					ExistingID:    g[i].ID,
					CandidateID:   g[j].ID,
					ExistingText:  strings.TrimSpace(g[i].Title + ": " + g[i].Content),
					CandidateText: strings.TrimSpace(g[j].Title + ": " + g[j].Content),
				})
			}
		}
	}
	if len(pairs) == 0 {
		return out
	}
	verdicts, ok := cli.CompareSemanticPairs(ctx, sovereign, pairs, 0.92)
	if !ok {
		return out
	}
	merged := map[string]bool{}
	contradicted := map[string]bool{}
	for _, v := range verdicts {
		if v.Duplicate && !merged[v.CandidateID] {
			merged[v.CandidateID] = true
			out.MergePairs = append(out.MergePairs, [2]string{v.ExistingID, v.CandidateID})
		} else if v.Contradicts && !contradicted[v.CandidateID] {
			contradicted[v.CandidateID] = true
			out.Contradictions = append(out.Contradictions, v.CandidateID)
		}
	}
	return out
}
