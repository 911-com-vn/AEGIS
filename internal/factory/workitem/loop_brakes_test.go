package workitem

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeFailureFingerprintStripsVolatileTokens(t *testing.T) {
	msg1 := "2026-12-28T10:11:12Z FAIL TestCartTotal run_01JXYZ1234567890 ptr=0x7ffee1234 uuid=550e8400-e29b-41d4-a716-446655440000\nexpected 42 got 21"
	msg2 := "2026-12-28T10:15:59Z FAIL TestCartTotal run_01JABC9999999999 ptr=0x7ffee9999 uuid=11111111-2222-3333-4444-555555555555\nexpected 42 got 21"
	fp1 := NormalizeFailureFingerprint("test_failed", msg1)
	fp2 := NormalizeFailureFingerprint("test_failed", msg2)
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected identical fingerprints after normalization: %q vs %q", fp1, fp2)
	}
	fp3 := NormalizeFailureFingerprint("test_failed", "different error completely")
	if fp1 == fp3 {
		t.Fatalf("expected different fingerprints for distinct errors")
	}
}

func TestLoopBrakeStopsImmediatelyOnSameFailureTwice(t *testing.T) {
	h, ctx := resilienceStart(t)
	// Attempt 1 fails -> should retry (attempt 2 dispatched)
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "failed", "", nil, "test_failed", "2026-12-28T10:00:00Z assert total == 42 failed"); err != nil {
		t.Fatal(err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 2 {
		t.Fatalf("expected retry #1 dispatched, got %d tasks", len(tasks))
	}
	// Attempt 2 fails with the EXACT same normalized failure -> MUST stop immediately (no attempt 3!)
	if err := h.svc.OnRunTerminal(ctx, tasks[1].RunID, "failed", "", nil, "test_failed", "2026-12-28T10:03:00Z assert total == 42 failed"); err != nil {
		t.Fatal(err)
	}
	if got := len(h.enqueuer.recorded()); got != 2 {
		t.Fatalf("expected same_failure_twice brake to stop before attempt 3, got %d tasks", got)
	}
	if state := resilienceState(t, h); state != StateAwaitingHuman {
		t.Fatalf("expected StateAwaitingHuman on same_failure_twice, got %s", state)
	}
}

func TestLoopBrakeStopsOnSpendCapExceeded(t *testing.T) {
	h, ctx := resilienceStart(t)
	h.svc.cfg.SpendCapExceeded = func(context.Context, WorkItem) (bool, error) {
		return true, nil
	}
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "failed", "", nil, "test_failed", "first failure"); err != nil {
		t.Fatal(err)
	}
	if got := len(h.enqueuer.recorded()); got != 1 {
		t.Fatalf("expected spend_cap brake to prevent retry, got %d tasks", got)
	}
	if state := resilienceState(t, h); state != StateAwaitingHuman {
		t.Fatalf("expected StateAwaitingHuman on spend_cap, got %s", state)
	}
}

func TestVerifyGateSanitizesProveAndRiskAndBlocksAgentSpoofing(t *testing.T) {
	trusted := HarnessVerifyPayload(map[string]any{
		"harness_verify": map[string]any{
			"passed":              false,
			"exit_code":           1,
			"suite_ok":            false,
			"red_before_ok":       false,
			"green_after_ok":      false,
			"proof_mode":          "red_green",
			"prove_reason":        "lazy_test_passed_on_base",
			"risk_level":          "high",
			"risk_shadow_mode":    true,
			"tests_lines_deleted": 7,
			"risk_reasons":        []any{"tests_lines_deleted:7"},
		},
	})
	agentOut := "```aegis-output\n{\"verify.passed\": true, \"verify.red_before_ok\": true, \"verify.risk_level\": \"low\", \"summary\": \"spoof attempt\"}\n```"
	merged := MergeTrustedOutputs(agentOut, trusted)
	if merged["verify.passed"] != false {
		t.Fatalf("expected trusted verify.passed=false, got %v", merged["verify.passed"])
	}
	if merged["verify.red_before_ok"] != false {
		t.Fatalf("expected trusted verify.red_before_ok=false, got %v", merged["verify.red_before_ok"])
	}
	if merged["verify.risk_level"] != "high" {
		t.Fatalf("expected trusted verify.risk_level=high, got %v", merged["verify.risk_level"])
	}
	if merged["verify.tests_lines_deleted"] != 7 {
		t.Fatalf("expected trusted verify.tests_lines_deleted=7, got %v", merged["verify.tests_lines_deleted"])
	}
}

func TestTailLinesCompressesToLast20(t *testing.T) {
	var lines []string
	for i := 1; i <= 35; i++ {
		lines = append(lines, "line")
	}
	tail := TailLines(strings.Join(lines, "\n"), 20)
	if got := len(strings.Split(tail, "\n")); got != 20 {
		t.Fatalf("expected 20 lines, got %d", got)
	}
}
