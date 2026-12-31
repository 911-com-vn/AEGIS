package lessons

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

// SelectRelevantLessons filters active factory lessons to at most topK items
// most relevant to the current work item using Google Gemini Decision 2 (~170ms),
// keeping agent prompts lean. Falls back to the first topK lessons when disabled,
// sovereign, or unavailable.
func SelectRelevantLessons(ctx context.Context, cli *decision.Client, sovereign bool, taskContext string, all []Lesson, topK int) []Lesson {
	if topK <= 0 {
		topK = maxPerRun
	}
	if len(all) <= topK || cli == nil || !cli.Enabled() || sovereign || strings.TrimSpace(taskContext) == "" {
		if len(all) > topK {
			return all[:topK]
		}
		return all
	}
	cands := make([]decision.RerankCandidate, len(all))
	byID := make(map[string]Lesson, len(all))
	for i, l := range all {
		cands[i] = decision.RerankCandidate{
			ID:     l.ID,
			Source: strings.Join(l.Files, ","),
			Text:   l.Text,
		}
		byID[l.ID] = l
	}
	ids, ok := cli.SelectRelevantItems(ctx, sovereign, taskContext, cands, topK, 0.35)
	if !ok || len(ids) == 0 {
		if len(all) > topK {
			return all[:topK]
		}
		return all
	}
	out := make([]Lesson, 0, len(ids))
	for _, id := range ids {
		if l, found := byID[id]; found {
			out = append(out, l)
		}
	}
	return out
}
