package budget

import (
	"regexp"
	"strings"
)

// F17-Δ6 #11: Separate Antigravity (agy) quota groups so exhausting Claude/GPT
// models never cools down Gemini models (adapted from Orca agy-quota-group.ts).
type AgyQuotaGroup string

const (
	AgyQuotaGemini AgyQuotaGroup = "gemini"
	AgyQuota3P     AgyQuotaGroup = "3p"
	AgyQuotaAll    AgyQuotaGroup = "all"
)

var (
	reAgyGeminiModel = regexp.MustCompile(`(?i)^(?:google/)?(?:gemini|gemma)-|^tab_`)
	reAgy3PModel     = regexp.MustCompile(`(?i)^(?:anthropic/|openai/)?(?:claude-|gpt-|o[134](?:-|$))`)
)

func AgyQuotaGroupForModel(model string) AgyQuotaGroup {
	id := strings.TrimSpace(model)
	if id == "" {
		return AgyQuotaAll
	}
	if reAgyGeminiModel.MatchString(id) {
		return AgyQuotaGemini
	}
	if reAgy3PModel.MatchString(id) {
		return AgyQuota3P
	}
	return AgyQuotaAll
}

// F17-Δ6 #12: Any exhausted bucket limits the tier; summarize by the MOST
// constrained bucket rather than averaging (adapted from Orca
// rate-limit-bucket-summary.ts).
func DeriveMostConstrainedWindow(buckets []UsageWindow) *UsageWindow {
	if len(buckets) == 0 {
		return nil
	}
	worst := buckets[0]
	for _, b := range buckets[1:] {
		if b.UsedPercent > worst.UsedPercent {
			worst = b
		}
	}
	out := worst
	return &out
}
