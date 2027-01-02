package integration

import (
	"fmt"
	"strings"
)

// PRWatchStatus represents the lifecycle state of an AEGIS PR watcher/fixer.
type PRWatchStatus string

const (
	PRWatchActive               PRWatchStatus = "active"
	PRWatchPausedHumanTakeover  PRWatchStatus = "paused_human_takeover"
	PRWatchEscalatedCIExhausted PRWatchStatus = "escalated_ci_exhausted"
)

// PRWatchState tracks the last commit SHA pushed by AEGIS and CI auto-fix
// attempts on a watched pull request (Orca ORC-23 / M1.4 / 911-695).
type PRWatchState struct {
	Repo               string
	PRNumber           int
	Branch             string
	Status             PRWatchStatus
	LastAgentPushedSHA string
	FixAttempts        int
	MaxFixAttempts     int
}

// PRWatchEvent is the normalized GitHub webhook event evaluated by the watcher.
type PRWatchEvent struct {
	EventKind  string // "pull_request_synchronize", "push", "check_suite_completed", "workflow_run_completed"
	HeadSHA    string
	Actor      string
	Conclusion string // "success", "failure", "timed_out", ...
	CheckName  string
}

// PRWatchDecision is the deterministic action returned by EvaluatePRWatchEvent.
type PRWatchDecision struct {
	NextStatus      PRWatchStatus
	Action          string // "noop", "pause_human_takeover", "trigger_ci_autofix", "escalate_human"
	ConsoleNotice   string
	FixAttemptIndex int
}

// EvaluatePRWatchEvent enforces two invariants:
//  1. Human-Takeover Auto-Pause: any `pull_request_synchronize` or `push`
//     whose HeadSHA differs from LastAgentPushedSHA immediately pauses the
//     watcher (`paused_human_takeover`) so AEGIS never fights or overwrites a
//     human developer's commits.
//  2. CI Auto-Fix Loop: when `check_suite_completed` / `workflow_run_completed`
//     reports failure on an active watcher's agent commit, AEGIS triggers an
//     automated CI-fix attempt up to MaxFixAttempts (default 3), then escalates.
func EvaluatePRWatchEvent(st PRWatchState, ev PRWatchEvent) PRWatchDecision {
	if st.Status == "" {
		st.Status = PRWatchActive
	}
	maxAttempts := st.MaxFixAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	kind := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ev.EventKind)), "github.")
	head := strings.TrimSpace(ev.HeadSHA)
	agentSHA := strings.TrimSpace(st.LastAgentPushedSHA)

	// 1. Human-Takeover Auto-Pause on unexpected external push/synchronize.
	if kind == "pull_request_synchronize" || kind == "push" {
		if head != "" && agentSHA != "" && !strings.EqualFold(head, agentSHA) {
			return PRWatchDecision{
				NextStatus: PRWatchPausedHumanTakeover,
				Action:     "pause_human_takeover",
				ConsoleNotice: fmt.Sprintf(
					"PR #%d (%s) paused: human commit %s detected (last agent SHA=%s, actor=%s)",
					st.PRNumber, st.Branch, shortSHA(head), shortSHA(agentSHA), ev.Actor,
				),
			}
		}
		return PRWatchDecision{NextStatus: st.Status, Action: "noop"}
	}

	// Never override a human-takeover pause on subsequent CI events.
	if st.Status == PRWatchPausedHumanTakeover {
		return PRWatchDecision{NextStatus: PRWatchPausedHumanTakeover, Action: "noop"}
	}

	// 2. CI Failure detection -> bounded auto-fix or human escalation.
	if kind == "check_suite_completed" || kind == "workflow_run_completed" {
		concl := strings.ToLower(strings.TrimSpace(ev.Conclusion))
		if concl == "failure" || concl == "timed_out" {
			if head != "" && agentSHA != "" && !strings.EqualFold(head, agentSHA) {
				// Failure belongs to a non-agent commit -> pause for human.
				return PRWatchDecision{
					NextStatus: PRWatchPausedHumanTakeover,
					Action:     "pause_human_takeover",
					ConsoleNotice: fmt.Sprintf(
						"PR #%d CI failure on external SHA %s; keeping hands off for human",
						st.PRNumber, shortSHA(head),
					),
				}
			}
			if st.FixAttempts >= maxAttempts {
				return PRWatchDecision{
					NextStatus: PRWatchEscalatedCIExhausted,
					Action:     "escalate_human",
					ConsoleNotice: fmt.Sprintf(
						"PR #%d CI failed (%s) after %d/%d auto-fix attempts; escalating to operator",
						st.PRNumber, ev.CheckName, st.FixAttempts, maxAttempts,
					),
				}
			}
			return PRWatchDecision{
				NextStatus:      PRWatchActive,
				Action:          "trigger_ci_autofix",
				FixAttemptIndex: st.FixAttempts + 1,
				ConsoleNotice: fmt.Sprintf(
					"PR #%d CI failed (%s) on %s; dispatching auto-fix attempt %d/%d",
					st.PRNumber, ev.CheckName, shortSHA(head), st.FixAttempts+1, maxAttempts,
				),
			}
		}
	}

	return PRWatchDecision{NextStatus: st.Status, Action: "noop"}
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
