package workitem

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

func resilienceStart(t *testing.T) (*wifHarness, context.Context) {
	t.Helper()
	h := wifNewHarness(t, wifBlueprintFiles())
	ctx := context.Background()
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	return h, ctx
}

func resilienceState(t *testing.T, h *wifHarness) string {
	t.Helper()
	wi, err := h.svc.Get(context.Background(), h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	return wi.State
}

func TestFailedRunIsRetriedAndCanStillSucceed(t *testing.T) {
	h, ctx := resilienceStart(t)
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "failed", "", nil, "run_failed", "flaky"); err != nil {
		t.Fatal(err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 2 || tasks[1].RunID == tasks[0].RunID {
		t.Fatalf("expected a second, new run: %d tasks", len(tasks))
	}
	if err := h.svc.OnRunTerminal(ctx, tasks[1].RunID, "completed", "done", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := len(h.enqueuer.recorded()); got != 3 {
		t.Fatalf("the next stage was not dispatched: %d tasks", got)
	}
}

func TestCancelledRunIsNotRetried(t *testing.T) {
	h, ctx := resilienceStart(t)
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "CANCELLED", "", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, state := len(h.enqueuer.recorded()), resilienceState(t, h); got != 1 || state != StateBlocked {
		t.Fatalf("tasks=%d state=%s", got, state)
	}
}

type failingEnqueuer struct{ calls int }

func (e *failingEnqueuer) Enqueue(context.Context, queue.DispatchTask) (string, error) {
	e.calls++
	return "", errors.New("queue down")
}

func TestEnqueueFailureBlocksWithoutRetry(t *testing.T) {
	h := wifNewHarness(t, wifBlueprintFiles())
	enq := &failingEnqueuer{}
	h.svc.cfg.Enqueuer = enq
	if err := h.svc.Advance(context.Background(), h.wi.ID); err != nil {
		t.Fatal(err)
	}
	if state := resilienceState(t, h); enq.calls != 1 || state != StateBlocked {
		t.Fatalf("calls=%d state=%s", enq.calls, state)
	}
}

func TestTimedOutRunIsCancelled(t *testing.T) {
	h, ctx := resilienceStart(t)
	var cancelled []string
	h.svc.cfg.CancelRun = func(_ context.Context, _, runID string) error {
		cancelled = append(cancelled, runID)
		return nil
	}
	start := h.svc.cfg.Now()
	h.svc.cfg.Now = func() time.Time { return start.Add(h.svc.cfg.StageTimeout + time.Minute) }
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatal(err)
	}
	if len(cancelled) != 1 || cancelled[0] != h.enqueuer.recorded()[0].RunID || resilienceState(t, h) != StateBlocked {
		t.Fatalf("cancelled=%v state=%s", cancelled, resilienceState(t, h))
	}
}

// A run committed but never sent (the gateway stopped in between) is retried.
func TestRunNeverSentIsDispatchedAgain(t *testing.T) {
	h, ctx := resilienceStart(t)
	first := h.enqueuer.recorded()[0]
	h.store.mu.Lock()
	for id, sr := range h.store.runs {
		sr.State, sr.CreatedAt = "queued", sr.CreatedAt.Add(-2*dispatchGrace)
		h.store.runs[id] = sr
	}
	h.store.mu.Unlock()
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatal(err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 2 || tasks[1].RunID == first.RunID {
		t.Fatalf("expected a new run, got %d tasks", len(tasks))
	}
}

func TestStageEntryLimitStopsALoop(t *testing.T) {
	h, ctx := resilienceStart(t)
	h.store.mu.Lock()
	for i := range maxStageEntries - 1 {
		id := "stgr_past" + string(rune('a'+i))
		h.store.runs[id] = StageRun{ID: id, WorkItemID: h.wi.ID, Stage: "spec", Kind: KindStage, State: "completed"}
		h.store.runOrder = append(h.store.runOrder, id)
	}
	h.store.mu.Unlock()
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "failed", "", nil, "run_failed", "x"); err != nil {
		t.Fatal(err)
	}
	if got, state := len(h.enqueuer.recorded()), resilienceState(t, h); got != 1 || state != StateBlocked {
		t.Fatalf("tasks=%d state=%s", got, state)
	}
}
