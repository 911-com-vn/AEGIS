package knowledge

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

// GroundingMinLen is the minimum trimmed prompt length before Step-0
// grounding retrieval is attempted. Configurable via env
// AEGIS_KNOWLEDGE_GROUNDING_MIN_LEN (default 40).
const GroundingMinLen = 40

// NeedsGrounding is the F12 D6 relevance precheck for Step-0 grounding.
// It returns false (skip retrieval) when the workspace has no knowledge
// or the prompt is too short to benefit from retrieval. This avoids
// spending tokens/cost on runs that need no grounding (Budget, N3).
//
// wsHasKnowledge is a per-workspace boolean cached and refreshed on
// ingest. F12 does not implement the cache (F12.1+); the caller passes
// the current value from the provider's metadata.
func NeedsGrounding(prompt, lane string, wsHasKnowledge bool) bool {
	if !wsHasKnowledge {
		return false
	}
	if len(strings.TrimSpace(prompt)) < GroundingMinLen {
		return false
	}
	return true
}

// NeedsGroundingSemantic applies deterministic NeedsGrounding first, then
// optionally consults Google Gemini Decision 2 (~150ms) to skip vector queries
// on generic prompts that need no workspace-specific knowledge. Never calls
// external APIs on sovereign workspaces and fails open to true on error.
func NeedsGroundingSemantic(ctx context.Context, cli *decision.Client, sovereign bool, prompt, lane string, wsHasKnowledge bool) bool {
	if !NeedsGrounding(prompt, lane, wsHasKnowledge) {
		return false
	}
	if cli == nil || !cli.Enabled() || sovereign {
		return true
	}
	needed, decided := cli.NeedsGroundingSemantic(ctx, sovereign, prompt, lane)
	if !decided {
		return true
	}
	return needed
}
