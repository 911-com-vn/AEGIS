package integration

import "testing"

func TestEvaluatePRWatchEventHumanTakeoverAutoPause(t *testing.T) {
	st := PRWatchState{
		Repo:               "911-com-vn/AEGIS",
		PRNumber:           232,
		Branch:             "feat/911-691-cow-worktree-fsync-journal",
		Status:             PRWatchActive,
		LastAgentPushedSHA: "a6891cf000000000000000000000000000000000",
		MaxFixAttempts:     3,
	}

	// Human pushes a different SHA -> immediate paused_human_takeover.
	dec := EvaluatePRWatchEvent(st, PRWatchEvent{
		EventKind: "pull_request_synchronize",
		HeadSHA:   "deadbeef11111111111111111111111111111111",
		Actor:     "cuongtranhung",
	})
	if dec.NextStatus != PRWatchPausedHumanTakeover || dec.Action != "pause_human_takeover" {
		t.Fatalf("expected pause_human_takeover, got %+v", dec)
	}

	// Subsequent CI failure while paused MUST NOT trigger auto-fix.
	st.Status = dec.NextStatus
	decAfter := EvaluatePRWatchEvent(st, PRWatchEvent{
		EventKind:  "check_suite_completed",
		HeadSHA:    "deadbeef11111111111111111111111111111111",
		Conclusion: "failure",
		CheckName:  "Lint + Go tests + Node unit",
	})
	if decAfter.Action != "noop" || decAfter.NextStatus != PRWatchPausedHumanTakeover {
		t.Fatalf("paused PR must stay paused on CI failure, got %+v", decAfter)
	}
}

func TestEvaluatePRWatchEventCIAutoFixAndEscalation(t *testing.T) {
	st := PRWatchState{
		Repo:               "911-com-vn/AEGIS",
		PRNumber:           232,
		Branch:             "feat/911-691-cow-worktree-fsync-journal",
		Status:             PRWatchActive,
		LastAgentPushedSHA: "a6891cf000000000000000000000000000000000",
		FixAttempts:        0,
		MaxFixAttempts:     2,
	}

	// Attempt 1 triggers CI auto-fix.
	d1 := EvaluatePRWatchEvent(st, PRWatchEvent{
		EventKind:  "workflow_run_completed",
		HeadSHA:    "a6891cf000000000000000000000000000000000",
		Conclusion: "failure",
		CheckName:  "Lint + Go tests + Node unit",
	})
	if d1.Action != "trigger_ci_autofix" || d1.FixAttemptIndex != 1 {
		t.Fatalf("expected trigger_ci_autofix attempt 1, got %+v", d1)
	}

	// Exhausted attempts -> escalate_human.
	st.FixAttempts = 2
	dEsc := EvaluatePRWatchEvent(st, PRWatchEvent{
		EventKind:  "check_suite_completed",
		HeadSHA:    "a6891cf000000000000000000000000000000000",
		Conclusion: "failure",
		CheckName:  "Lint + Go tests + Node unit",
	})
	if dEsc.Action != "escalate_human" || dEsc.NextStatus != PRWatchEscalatedCIExhausted {
		t.Fatalf("expected escalate_human, got %+v", dEsc)
	}
}
