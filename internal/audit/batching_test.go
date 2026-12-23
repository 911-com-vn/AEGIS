package audit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeBatchLedger records the batches it is asked to write, so a test can
// assert that group commit actually grouped.
type fakeBatchLedger struct {
	mu       sync.Mutex
	batches  [][]Event
	seq      int64
	closed   bool
	failWith error
}

func (f *fakeBatchLedger) Append(ctx context.Context, ev Event) (int64, error) {
	seqs, err := f.AppendBatch(ctx, []Event{ev})
	if err != nil {
		return 0, err
	}
	return seqs[0], nil
}

func (f *fakeBatchLedger) AppendBatch(_ context.Context, evs []Event) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	out := make([]int64, len(evs))
	for i := range evs {
		f.seq++
		out[i] = f.seq
	}
	f.batches = append(f.batches, evs)
	return out, nil
}

func (f *fakeBatchLedger) Replay(context.Context, int64, int) ([]Event, error) { return nil, nil }

func (f *fakeBatchLedger) ReplayChain(context.Context, int64, int) ([]ChainRow, error) {
	return nil, nil
}

func (f *fakeBatchLedger) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeBatchLedger) batchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.batches)
}

func (f *fakeBatchLedger) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func ev(action string) Event {
	return Event{
		OccurredAt:     time.Now(),
		TenantID:       "tnt_test",
		WorkspaceID:    "ws_test",
		PrincipalID:    "pr_test",
		Action:         action,
		Outcome:        "ok",
		AuthorityChain: []string{"pr_test"},
	}
}

func TestBatchingLedgerAppendReturnsSeq(t *testing.T) {
	inner := &fakeBatchLedger{}
	b := NewBatchingLedger(inner, 8, 50*time.Millisecond)
	defer b.Close()

	for i, action := range []string{"a", "b", "c"} {
		seq, err := b.Append(context.Background(), ev(action))
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if seq != int64(i+1) {
			t.Fatalf("append %d: seq = %d, want %d", i, seq, i+1)
		}
	}
}

func TestBatchingLedgerGroupsAppends(t *testing.T) {
	inner := &fakeBatchLedger{}
	// A batch that never fills: everything queued inside the wait window
	// must land in ONE transaction.
	b := NewBatchingLedger(inner, 64, 300*time.Millisecond)
	defer b.Close()

	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := b.Append(context.Background(), ev("act")); err != nil {
				t.Errorf("append: %v", err)
			}
		}(i)
	}
	wg.Wait()

	if got := inner.batchCount(); got >= n {
		t.Fatalf("group commit did not group: %d transactions for %d appends", got, n)
	}
	if got := inner.batchCount(); got == 0 {
		t.Fatal("no transaction was written")
	}
}

func TestBatchingLedgerConcurrentAppendsGetDistinctSeqs(t *testing.T) {
	inner := &fakeBatchLedger{}
	b := NewBatchingLedger(inner, 4, 20*time.Millisecond)
	defer b.Close()

	const n = 50
	seqs := make([]int64, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			seq, err := b.Append(context.Background(), ev("act"))
			if err != nil {
				t.Errorf("append %d: %v", i, err)
				return
			}
			seqs[i] = seq
		}(i)
	}
	wg.Wait()

	seen := map[int64]bool{}
	for i, s := range seqs {
		if s == 0 {
			t.Fatalf("append %d: no seq returned", i)
		}
		if seen[s] {
			t.Fatalf("seq %d handed out twice", s)
		}
		seen[s] = true
	}
	if len(seen) != n {
		t.Fatalf("got %d distinct seqs, want %d", len(seen), n)
	}
}

func TestBatchingLedgerBatchFailureReachesEveryCaller(t *testing.T) {
	inner := &fakeBatchLedger{failWith: errors.New("db down")}
	b := NewBatchingLedger(inner, 4, 20*time.Millisecond)
	defer b.Close()

	_, err := b.Append(context.Background(), ev("act"))
	if err == nil {
		t.Fatal("expected the batch error to reach the caller")
	}
}

func TestBatchingLedgerCloseDrainsQueuedAppends(t *testing.T) {
	inner := &fakeBatchLedger{}
	// A long wait: the append is still queued when Close arrives.
	b := NewBatchingLedger(inner, 64, 5*time.Second)

	res := make(chan error, 1)
	go func() {
		_, err := b.Append(context.Background(), ev("act"))
		res <- err
	}()

	// Let the append be queued.
	time.Sleep(50 * time.Millisecond)
	if err := b.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-res:
		if err != nil {
			t.Fatalf("queued append failed during close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued append never resolved - Close did not drain")
	}
	if !inner.isClosed() {
		t.Fatal("inner ledger was not closed")
	}
}

func TestBatchingLedgerAppendAfterCloseFails(t *testing.T) {
	inner := &fakeBatchLedger{}
	b := NewBatchingLedger(inner, 8, 20*time.Millisecond)
	b.Close()

	if _, err := b.Append(context.Background(), ev("act")); !errors.Is(err, ErrLedgerClosed) {
		t.Fatalf("err = %v, want ErrLedgerClosed", err)
	}
}

func TestBatchingLedgerAppendWithDoneContextDoesNotQueue(t *testing.T) {
	inner := &fakeBatchLedger{}
	b := NewBatchingLedger(inner, 8, 20*time.Millisecond)
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Append(ctx, ev("act")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got := inner.batchCount(); got != 0 {
		t.Fatalf("a cancelled append was queued anyway (%d transactions)", got)
	}
}
