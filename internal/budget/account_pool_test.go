package budget

import "testing"

func TestPickAccountRespectsBuffersAndResetOrder(t *testing.T) {
	now := int64(1_000_000)
	cands := []AccountCandidate{
		// Short window (5h) at 86% used => hits 15% buffer => unusable.
		{AccountID: "acct_near_limit", Primary: &UsageWindow{UsedPercent: 86, WindowDurationMins: 300, ResetsAt: now + 600}},
		// Resets later.
		{AccountID: "acct_later", Primary: &UsageWindow{UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: now + 7200}},
		// Resets sooner and usable.
		{AccountID: "acct_soon", Primary: &UsageWindow{UsedPercent: 30, WindowDurationMins: 10080, ResetsAt: now + 1800}},
	}
	if got := PickAccount(cands, "", now, true); got != "acct_soon" {
		t.Fatalf("PickAccount = %q, want acct_soon", got)
	}
	// Expired window resets used to 0%.
	cands[0].Primary.ResetsAt = now - 1
	if got := PickAccount(cands, "", now, true); got != "acct_later" && got != "acct_soon" {
		t.Fatalf("unexpected pick %q", got)
	}
	// All exhausted with openOnly=true returns "".
	exhausted := []AccountCandidate{
		{AccountID: "a", Primary: &UsageWindow{UsedPercent: 95, WindowDurationMins: 10080, ResetsAt: now + 3600}},
	}
	if got := PickAccount(exhausted, "", now, true); got != "" {
		t.Fatalf("openOnly exhausted = %q, want empty", got)
	}
	if got := PickAccount(exhausted, "", now, false); got != "a" {
		t.Fatalf("fallback exhausted = %q, want a", got)
	}
}

func TestPickSpreadAccountBalancesActiveRuns(t *testing.T) {
	now := int64(1_000_000)
	cands := []AccountCandidate{
		{AccountID: "a1", Primary: &UsageWindow{UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: now + 3600}},
		{AccountID: "a2", Primary: &UsageWindow{UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: now + 3600}},
	}
	active := map[string]int{"a1": 4, "a2": 0}
	got := PickSpreadAccount(cands, "a1", now, func(id string) int { return active[id] }, true)
	if got != "a2" {
		t.Fatalf("PickSpreadAccount = %q, want a2", got)
	}
}
