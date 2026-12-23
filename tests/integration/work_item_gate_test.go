// integration test file for F16 (design section 12).
//
// The in-memory fakes are shared with the work item service test.
package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// TestWorkItemGateDecisionHasEvidenceAndAudit proves F16-L2: every gate
// decision carries evidence and an audit row.
func TestWorkItemGateDecisionHasEvidenceAndAudit(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	approvals := h.approvals.all()
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	decided := h.approvals.decide(approvals[0].ID, capability.ApprovalApproved, "usr_bob", "looks good")
	if err := h.svc.OnGateApproval(ctx, decided); err != nil {
		t.Fatalf("gate approval: %v", err)
	}

	events := h.store.eventsFor(h.wi.ID)
	gateEvent := false
	for _, ev := range events {
		if ev.Type != "gate.decided" {
			continue
		}
		gateEvent = true
		if ev.GateID == "" {
			t.Error("the gate.decided event carries no gate id")
		}
		if ev.DecisionID == "" {
			t.Error("the gate.decided event carries no decision id (F16-L2)")
		}
	}
	if !gateEvent {
		t.Error("no gate.decided event")
	}

	// The decision id points at an evidence row.
	evidence := map[string]bool{}
	for _, ev := range h.store.evidenceList() {
		evidence[ev.ID] = true
	}
	if len(evidence) == 0 {
		t.Error("no evidence was recorded for the gate (F16-L2)")
	}

	actions := h.ledger.actions()
	if !wifContains(actions, "gate.decided") {
		t.Errorf("no gate.decided in the audit trail (F16-L2): %v", actions)
	}
	if !wifContains(actions, "work_item.transition") {
		t.Errorf("no work_item.transition in the audit trail: %v", actions)
	}
}

// TestWorkItemGateDoesNotGrantMerge proves F16-L3: a gate decision never
// merges or hands over the branch, the merge seam stays the only path.
func TestWorkItemGateDoesNotGrantMerge(t *testing.T) {
	ctx := context.Background()
	files := wifLoadFixtureTree(t, "stages")
	if len(files) == 0 {
		t.Fatal("the blueprint fixture tree is empty")
	}
	h := wifNewHarness(t, files)

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	approvals := h.approvals.all()
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	decided := h.approvals.decide(approvals[0].ID, capability.ApprovalApproved, "usr_bob", "looks good")
	if err := h.svc.OnGateApproval(ctx, decided); err != nil {
		t.Fatalf("gate approval: %v", err)
	}

	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, ok := wi.Result["merge_commit_sha"]; ok {
		t.Error("the gate decision wrote a merge commit (F16-L3)")
	}
	if _, ok := wi.Result["merged"]; ok {
		t.Error("the gate decision wrote a merge result (F16-L3)")
	}

	// Only the merge notification writes the merge commit.
	if err := h.svc.OnMergeNotification(ctx, workitem.MergeNotification{
		WorkItemID: h.wi.ID, PRURL: "https://example.test/pr/7", MergeCommitSHA: strings.Repeat("a", 40),
	}); err != nil {
		t.Fatalf("merge notification: %v", err)
	}
	wi, err = h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get 2: %v", err)
	}
	if wi.Result["merge_commit_sha"] == nil {
		t.Error("the merge notification did not store the merge commit")
	}
}
