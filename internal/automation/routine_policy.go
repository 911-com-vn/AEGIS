package automation

import (
	"regexp"
	"strings"
)

// F17-Δ5 #11 + F17-Δ6 #61: Quiet Routine Exit & Side-Thread Isolation.
// Hardened against Markdown code fences and fused model tokens (e.g. NO_REPLYgm)
// following Orca `src/shared/bot-quiet-result.ts`.

const (
	QuietNoUpdateSentinel = "routine_no_update"
	QuietNoReplyMarker    = "NO_REPLY"
	ThreadScopeMain       = "main"
	ThreadScopeSide       = "side"
)

// Linear-time anchored marker line matcher (no catastrophic backtracking).
var reQuietMarkerLine = regexp.MustCompile(`(?i)^[` + "`" + `*_]*(?:routine_no_update|NO_REPLY)(?:[` + "`" + `*_.!]*|[^\s_]\S{0,15})?$`)

type RoutineOutputDecision struct {
	Suppress    bool   `json:"suppress"`
	ThreadScope string `json:"thread_scope"`
	Reason      string `json:"reason"`
}

func isQuietMarkerOnly(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	inFence := false
	seenMarker := false
	for _, rawLine := range strings.Split(trimmed, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			return false // any fenced code block means real content
		}
		if inFence {
			return false
		}
		if line == "" {
			continue
		}
		if reQuietMarkerLine.MatchString(line) {
			seenMarker = true
			continue
		}
		return false
	}
	return seenMarker
}

func EvaluateRoutineOutput(output, configuredScope string) RoutineOutputDecision {
	scope := strings.ToLower(strings.TrimSpace(configuredScope))
	if scope != ThreadScopeSide {
		scope = ThreadScopeMain
	}
	if isQuietMarkerOnly(output) {
		return RoutineOutputDecision{
			Suppress:    true,
			ThreadScope: scope,
			Reason:      QuietNoUpdateSentinel,
		}
	}
	return RoutineOutputDecision{
		Suppress:    false,
		ThreadScope: scope,
		Reason:      "publish",
	}
}
