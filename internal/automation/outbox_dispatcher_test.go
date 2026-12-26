package automation

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

type fakeOutboxStore struct {
	events    []OutboxEvent
	processed []int64
}

func (f *fakeOutboxStore) ClaimPending(_ context.Context, _ int) ([]OutboxEvent, error) {
	return f.events, nil
}
func (f *fakeOutboxStore) MarkProcessed(_ context.Context, ids []int64) error {
	f.processed = append(f.processed, ids...)
	return nil
}

type outboxTestEnqueuer struct {
	payloads []queue.DispatchTask
}

func (f *outboxTestEnqueuer) Enqueue(_ context.Context, p queue.DispatchTask) (string, error) {
	f.payloads = append(f.payloads, p)
	return p.RunID, nil
}

type fakeOccurrenceLocker struct {
	seen map[string]bool
}

func (f *fakeOccurrenceLocker) Acquire(_ context.Context, key string, _ time.Duration) (bool, error) {
	if f.seen[key] {
		return false, nil
	}
	f.seen[key] = true
	return true, nil
}

func TestOutboxDispatcherMatchesOpsAndPreventsLoop(t *testing.T) {
	store := NewInMemoryAutomationStore()
	_ = store.Create(t.Context(), Automation{
		ID:          "aut_deals",
		WorkspaceID: "ws_default",
		Enabled:     true,
		Trigger: Trigger{
			Kind:      TriggerDBChange,
			TableSlug: "deals",
			Ops:       []string{"insert", "update"},
		},
		Template: TaskTemplate{
			WorkspaceID: "ws_default",
			PrincipalID: "usr_admin",
			Prompt:      "Review deal update",
			Engine:      "claude",
		},
	})
	_ = store.Create(t.Context(), Automation{
		ID:          "aut_ai_loop",
		WorkspaceID: "ws_default",
		Enabled:     true,
		Trigger: Trigger{
			Kind:      TriggerDBChange,
			TableSlug: "deals",
			Ops:       []string{"update"},
		},
		Template: TaskTemplate{
			WorkspaceID: "ws_default",
			PrincipalID: "usr_admin",
			Prompt:      "AI enrich",
			Engine:      "ai_autofill",
		},
	})

	outbox := &fakeOutboxStore{
		events: []OutboxEvent{
			{ID: 1, WorkspaceID: "ws_default", TableSlug: "deals", RecordID: "rec_1", Op: "update", NewData: json.RawMessage(`{"amount":10}`), SkipAIFields: true},
			{ID: 2, WorkspaceID: "ws_default", TableSlug: "deals", RecordID: "rec_2", Op: "delete"},
			{ID: 3, WorkspaceID: "ws_other", TableSlug: "deals", RecordID: "rec_3", Op: "insert"},
		},
	}
	enq := &outboxTestEnqueuer{}
	d := &OutboxDispatcher{Outbox: outbox, Store: store, Enq: enq, Locker: &fakeOccurrenceLocker{seen: map[string]bool{}}}
	n, err := d.Tick(t.Context(), time.Now().UTC())
	if err != nil {
		t.Fatalf("Tick error: %v", err)
	}
	if n != 1 || len(enq.payloads) != 1 {
		t.Fatalf("expected exactly 1 dispatch (aut_deals on rec_1; ai_autofill skipped), got %d %+v", n, enq.payloads)
	}
	if len(outbox.processed) != 3 {
		t.Fatalf("expected all 3 outbox rows marked processed, got %+v", outbox.processed)
	}
}
