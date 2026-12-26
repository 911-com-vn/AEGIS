package workitem

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/capability"
)

func countEventType(events []Event, typ string) int {
	n := 0
	for _, ev := range events {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func TestTickIdempotency_AwaitingGateAndAfterApproval_NoDuplicateEvents(t *testing.T) {
	h := wifNewHarness(t, wifBlueprintFiles())
	ctx := context.Background()

	// Entry -> spec stage.
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("Advance entry: %v", err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 1 {
		t.Fatalf("expected 1 dispatched spec task, got %d", len(tasks))
	}
	// Complete spec -> advances to implement.
	if err := h.svc.OnRunTerminal(ctx, tasks[0].RunID, "completed", "```aegis-output\n{\"summary\":\"spec ok\",\"outputs\":{}}\n```", nil, "", ""); err != nil {
		t.Fatalf("OnRunTerminal spec: %v", err)
	}
	tasks = h.enqueuer.recorded()
	if len(tasks) != 2 {
		t.Fatalf("expected 2 dispatched tasks (spec + implement), got %d", len(tasks))
	}

	// Complete implement -> opens review_gate and moves work item to awaiting_gate.
	if err := h.svc.OnRunTerminal(ctx, tasks[1].RunID, "completed", "```aegis-output\n{\"summary\":\"impl ok\",\"outputs\":{}}\n```", nil, "", ""); err != nil {
		t.Fatalf("OnRunTerminal implement: %v", err)
	}

	cur, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cur.State != StateAwaitingGate {
		t.Fatalf("expected awaiting_gate, got %q", cur.State)
	}

	// Simulate 5 consecutive 10s ticks while waiting for human approval.
	for i := 0; i < 5; i++ {
		if err := h.svc.Tick(ctx); err != nil {
			t.Fatalf("Tick #%d: %v", i+1, err)
		}
	}

	events, _, err := h.store.ListEvents(ctx, h.wi.ID, 0, 200, "")
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if got := countEventType(events, "stage.completed"); got != 2 {
		t.Fatalf("expected exactly 2 stage.completed (spec + implement) after 5 ticks in awaiting_gate, got %d", got)
	}
	if got := countEventType(events, "gate.opened"); got != 1 {
		t.Fatalf("expected exactly 1 gate.opened, got %d", got)
	}

	// Approve the pending gate directly in the approval store (no hook), then Tick()
	// must poll pending gates via svcPollPendingGates and advance to done cleanly.
	gates, err := h.store.OpenGates(ctx, h.wi.ID)
	if err != nil || len(gates) != 1 {
		t.Fatalf("OpenGates: err=%v len=%d", err, len(gates))
	}
	h.approvals.decide(gates[0].ApprovalID, capability.ApprovalApproved, "usr_admin", "approved in test")

	if err := h.svc.Tick(ctx); err != nil {
		t.Fatalf("Tick after approval: %v", err)
	}
	// Run another Tick to verify terminal state stays completely silent.
	if err := h.svc.Tick(ctx); err != nil {
		t.Fatalf("Tick after done: %v", err)
	}

	finalWI, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("Get final: %v", err)
	}
	if finalWI.State != StateDone {
		t.Fatalf("expected done after polled gate approval, got %q", finalWI.State)
	}
	if finalWI.ActiveStageRunID != "" {
		t.Fatalf("expected ActiveStageRunID cleared on done, got %q", finalWI.ActiveStageRunID)
	}
	finalEvents, _, err := h.store.ListEvents(ctx, h.wi.ID, 0, 200, "")
	if err != nil {
		t.Fatalf("ListEvents final: %v", err)
	}
	if got := countEventType(finalEvents, "stage.completed"); got != 2 {
		t.Fatalf("expected exactly 2 stage.completed total, got %d", got)
	}
	if got := countEventType(finalEvents, "work_item.completed"); got != 1 {
		t.Fatalf("expected exactly 1 work_item.completed total, got %d", got)
	}
}

func TestTickIdempotency_StageFailedBlocked_NoDuplicateEvents(t *testing.T) {
	h := wifNewHarness(t, wifBlueprintFiles())
	ctx := context.Background()

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("Advance entry: %v", err)
	}
	// The run and both retries fail.
	for i := 0; i <= maxStageRetries; i++ {
		tasks := h.enqueuer.recorded()
		if len(tasks) != i+1 {
			t.Fatalf("expected %d dispatched tasks, got %d", i+1, len(tasks))
		}
		if err := h.svc.OnRunTerminal(ctx, tasks[i].RunID, "failed", "", nil, "run_failed", "agent_failure"); err != nil {
			t.Fatalf("OnRunTerminal failed: %v", err)
		}
	}

	// Simulate 5 consecutive ticks while blocked.
	for i := 0; i < 5; i++ {
		if err := h.svc.Tick(ctx); err != nil {
			t.Fatalf("Tick #%d: %v", i+1, err)
		}
	}

	cur, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cur.State != StateBlocked {
		t.Fatalf("expected blocked, got %q", cur.State)
	}
	if cur.ActiveStageRunID != "" {
		t.Fatalf("expected ActiveStageRunID cleared when blocked on stage_failed, got %q", cur.ActiveStageRunID)
	}

	events, _, err := h.store.ListEvents(ctx, h.wi.ID, 0, 200, "")
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if got := countEventType(events, "stage.failed"); got != 3 {
		t.Fatalf("expected exactly 3 stage.failed after 5 ticks in blocked, got %d", got)
	}
	if got := countEventType(events, "work_item.transition"); got != 1 {
		t.Fatalf("expected exactly 1 work_item.transition after 5 ticks in blocked, got %d", got)
	}
}
