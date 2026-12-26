package automation

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

type fakeTxOutboxStore struct {
	events    []OutboxEvent
	processed []int64
	usedTx    bool
	committed bool
}

func (f *fakeTxOutboxStore) ClaimPending(context.Context, int) ([]OutboxEvent, error) {
	return nil, errors.New("should use ProcessPendingTx when available")
}

func (f *fakeTxOutboxStore) MarkProcessed(context.Context, []int64) error {
	return errors.New("should use ProcessPendingTx when available")
}

func (f *fakeTxOutboxStore) ProcessPendingTx(ctx context.Context, _ int, fn func(context.Context, []OutboxEvent) ([]int64, error)) error {
	f.usedTx = true
	ids, err := fn(ctx, f.events)
	if err != nil {
		return err
	}
	f.processed = ids
	f.committed = true
	return nil
}

type noopTxEnq struct{ tasks []queue.DispatchTask }

func (e *noopTxEnq) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	e.tasks = append(e.tasks, t)
	return t.RunID, nil
}

func (e *noopTxEnq) Ping(context.Context) error { return nil }

func TestOutboxDispatcherPrefersTransactionalClaim(t *testing.T) {
	store := NewInMemoryAutomationStore()
	_ = store.Create(context.Background(), Automation{
		ID:          "aut_tx_1",
		WorkspaceID: "ws_1",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerDBChange, TableSlug: "leads", Ops: []string{"insert"}},
		Template:    TaskTemplate{WorkspaceID: "ws_1", PrincipalID: "usr_1", Prompt: "Handle lead"},
	})
	ob := &fakeTxOutboxStore{
		events: []OutboxEvent{
			{ID: 7, WorkspaceID: "ws_1", TableSlug: "leads", RecordID: "rec_7", Op: "insert", NewData: json.RawMessage(`{"name":"Ada"}`)},
		},
	}
	enq := &noopTxEnq{}
	d := &OutboxDispatcher{Outbox: ob, Store: store, Enq: enq}
	n, err := d.Tick(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("Tick error: %v", err)
	}
	if !ob.usedTx || !ob.committed {
		t.Fatalf("expected ProcessPendingTx to be used and committed, got usedTx=%v committed=%v", ob.usedTx, ob.committed)
	}
	if n != 1 || len(enq.tasks) != 1 || len(ob.processed) != 1 || ob.processed[0] != 7 {
		t.Fatalf("unexpected dispatch result: n=%d tasks=%d processed=%v", n, len(enq.tasks), ob.processed)
	}
}
