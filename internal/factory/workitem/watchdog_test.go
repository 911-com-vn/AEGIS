package workitem

import (
	"errors"
	"testing"
)

func TestWatchdog_ComputeStopFingerprint_DeterministicAndConfigSensitive(t *testing.T) {
	wi := WorkItem{ID: "wi_01", State: StateDone, CurrentStage: "review"}
	runsA := []StageRun{
		{ID: "sr_2", Stage: "review", Attempt: 1, State: "completed"},
		{ID: "sr_1", Stage: "implement", Attempt: 1, State: "completed"},
	}
	runsB := []StageRun{runsA[1], runsA[0]}
	cfg := WatchdogConfig{WatchdogWorker: "review", Instructions: "Require green CI link", Enabled: true}

	fp1 := ComputeStopFingerprint(wi, runsA, []string{"apr_b", "apr_a"}, cfg)
	fp2 := ComputeStopFingerprint(wi, runsB, []string{"apr_a", "apr_b"}, cfg)
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected order-independent SHA-256 fingerprint, got %q vs %q", fp1, fp2)
	}

	cfgChanged := cfg
	cfgChanged.Instructions = "Also verify migration checksum"
	fp3 := ComputeStopFingerprint(wi, runsA, []string{"apr_a", "apr_b"}, cfgChanged)
	if fp3 == fp1 {
		t.Fatalf("expected instructions change to invalidate stop fingerprint")
	}
}

func TestWatchdog_EvaluateWatchdog_SuppressesDuplicatesAndExcludesSelfOrigin(t *testing.T) {
	wi := WorkItem{ID: "wi_01", State: StateBlocked, CurrentStage: "implement"}
	runs := []StageRun{{ID: "sr_1", Stage: "implement", Attempt: 1, State: "failed"}}
	cfg := WatchdogConfig{WatchdogWorker: "foreman", Enabled: true}

	ev := EvaluateWatchdog(wi, OriginKindUser, runs, nil, cfg)
	if !ev.ShouldTrigger || ev.Fingerprint == "" {
		t.Fatalf("expected trigger on new stopped state, got %+v", ev)
	}

	// Same fingerprint -> suppressed.
	cfg.LastReviewedFingerprint = ev.Fingerprint
	evDup := EvaluateWatchdog(wi, OriginKindUser, runs, nil, cfg)
	if evDup.ShouldTrigger || evDup.Reason != "fingerprint_already_reviewed" {
		t.Fatalf("expected duplicate fingerprint suppression, got %+v", evDup)
	}

	// Watchdog's own review item -> excluded to prevent recursion.
	cfg.LastReviewedFingerprint = ""
	evSelf := EvaluateWatchdog(wi, OriginKindWatchdogReview, runs, nil, cfg)
	if evSelf.ShouldTrigger || evSelf.Reason != "self_origin_excluded" {
		t.Fatalf("expected self-origin exclusion, got %+v", evSelf)
	}

	// Active stage run -> live, do not fire.
	evLive := EvaluateWatchdog(wi, OriginKindUser, []StageRun{{ID: "sr_2", State: "running"}}, nil, cfg)
	if evLive.ShouldTrigger || evLive.Reason != "active_stage_run" {
		t.Fatalf("expected live suppression when stage run active, got %+v", evLive)
	}
}

func TestWatchdog_ScopeEnforcement_R17(t *testing.T) {
	scope := WatchdogScope{WatchdogID: "wdg_1", WorkspaceID: "ws_a", WorkItemID: "wi_1"}

	if err := CheckWatchdogScopeMutation(scope, "ws_a", "wi_1", WatchdogActionCommentFollowup); err != nil {
		t.Fatalf("expected in-scope followup allowed, got %v", err)
	}
	if err := CheckWatchdogScopeMutation(scope, "ws_b", "wi_1", WatchdogActionCommentFollowup); !errors.Is(err, ErrWatchdogScopeDenied) {
		t.Fatalf("expected cross-workspace denied, got %v", err)
	}
	if err := CheckWatchdogScopeMutation(scope, "ws_a", "wi_2", WatchdogActionCommentFollowup); !errors.Is(err, ErrWatchdogScopeDenied) {
		t.Fatalf("expected cross-work-item denied, got %v", err)
	}
	for _, forbidden := range []WatchdogAction{WatchdogActionApproveGate, WatchdogActionMutateFactory, WatchdogActionMutateWatchdog} {
		if err := CheckWatchdogScopeMutation(scope, "ws_a", "wi_1", forbidden); !errors.Is(err, ErrWatchdogScopeDenied) {
			t.Fatalf("expected %s denied under R17, got %v", forbidden, err)
		}
	}
}
