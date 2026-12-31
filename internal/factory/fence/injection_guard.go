package fence

import (
	"context"

	"github.com/aegis/aegis/internal/decision"
)

// ScreenUntrustedBatch screens a slice of untrusted external payloads (GitHub
// issues, comments, chat inputs, or RAG snippets) via Google Gemini Decision 2.
// Fails open to (nil, false) when Decision 2 is disabled, sovereign, or unavailable,
// preserving existing fence.Wrap deterministic isolation.
func ScreenUntrustedBatch(ctx context.Context, cli *decision.Client, sovereign bool, items []decision.UntrustedItem, minConfidence float64) ([]decision.InjectionVerdict, bool) {
	if cli == nil || !cli.Enabled() || sovereign || len(items) == 0 {
		return nil, false
	}
	return cli.ScreenUntrustedBatch(ctx, sovereign, items, minConfidence)
}

// ScreenSingle screens one untrusted artifact and returns its verdict plus ok=true
// when evaluated by Decision 2.
func ScreenSingle(ctx context.Context, cli *decision.Client, sovereign bool, id, source, text string, minConfidence float64) (decision.InjectionVerdict, bool) {
	verdicts, ok := ScreenUntrustedBatch(ctx, cli, sovereign, []decision.UntrustedItem{{
		ID: id, Source: source, Text: text,
	}}, minConfidence)
	if !ok || len(verdicts) == 0 {
		return decision.InjectionVerdict{}, false
	}
	return verdicts[0], true
}
