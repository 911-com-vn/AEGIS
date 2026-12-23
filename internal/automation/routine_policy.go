package automation

import "strings"

// F17-Δ5 #11: Quiet Routine Exit & Side-Thread Isolation
// (mirrors OpenBot docs/routines.md).

const (
	QuietNoUpdateSentinel = "routine_no_update"
	ThreadScopeMain       = "main"
	ThreadScopeSide       = "side"
)

type RoutineOutputDecision struct {
	Suppress    bool   `json:"suppress"`
	ThreadScope string `json:"thread_scope"`
	Reason      string `json:"reason"`
}

func EvaluateRoutineOutput(output, configuredScope string) RoutineOutputDecision {
	scope := strings.ToLower(strings.TrimSpace(configuredScope))
	if scope != ThreadScopeSide {
		scope = ThreadScopeMain
	}
	trimmed := strings.TrimSpace(output)
	if trimmed == "" || strings.EqualFold(trimmed, QuietNoUpdateSentinel) || strings.Contains(trimmed, QuietNoUpdateSentinel) {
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
