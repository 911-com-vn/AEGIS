package audit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Group-commit defaults.
//
// The audit chain takes a cluster-wide advisory lock per write. One lock
// per row puts a hard ceiling on the whole gateway: every authenticated
// request serialises on the same lock. Group commit pays that lock, the
// prev_hash read and the INSERT once per batch instead of once per row.
//
// The batching ledger below is what cmd/gatewayd wires up; it was
// referenced from there since 2026-09-20 but never implemented, so
// `cmd/gatewayd` has not compiled since.
const (
	// DefaultBatchSize is the maximum number of rows one batch
	// transaction commits.
	DefaultBatchSize = 64

	// DefaultBatchWait is how long a partial batch waits for more rows
	// before it is committed anyway. It bounds the added latency: an
	// Append waits at most this long for its batch.
	DefaultBatchWait = 50 * time.Millisecond

	// defaultBatchTimeout bounds one batch transaction. The batch is
	// flushed from the flusher goroutine, not from the request that
	// queued it, so the request context cannot be used here: Fiber
	// reuses the underlying fasthttp.RequestCtx after the handler
	// returns (see internal/audit/middleware.go).
	defaultBatchTimeout = 30 * time.Second
)

// ErrLedgerClosed is returned by Append after the ledger has been closed.
var ErrLedgerClosed = errors.New("audit ledger is closed")

// BatchAppender is a Ledger that can append a whole batch of events in
// one transaction.
//
// BatchingLedger needs it because the win comes from ONE advisory lock,
// ONE prev_hash read and ONE INSERT for N rows - which the row-at-a-time
// Ledger interface cannot express. Appending N rows through Ledger.Append
// would take N locks and N round trips, i.e. no win at all.
type BatchAppender interface {
	Ledger
	// AppendBatch appends the events in order and returns one
	// ledger_seq per event, in the same order.
	AppendBatch(ctx context.Context, evs []Event) ([]int64, error)
}

// pendingAppend is one queued Append waiting for its batch to commit.
type pendingAppend struct {
	ev   Event
	seq  int64
	err  error
	done chan struct{}
}

// BatchingLedger wraps a BatchAppender and commits Appends in groups.
//
// Append stays synchronous: the caller gets its ledger_seq or the real
// error, exactly as with the plain ledger. Only the database work is
// shared.
type BatchingLedger struct {
	inner     BatchAppender
	batchSize int
	batchWait time.Duration

	mu      sync.Mutex
	pending []*pendingAppend
	closed  bool

	wake   chan struct{}
	closeC chan struct{}
	wg     sync.WaitGroup
}

// NewBatchingLedger returns a Ledger that group-commits appends through
// inner. A batchSize <= 0 falls back to DefaultBatchSize, a batchWait <= 0
// to DefaultBatchWait.
//
// The inner ledger is owned by the returned BatchingLedger: Close drains
// the queue and then closes it.
func NewBatchingLedger(inner BatchAppender, batchSize int, batchWait time.Duration) *BatchingLedger {
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	if batchWait <= 0 {
		batchWait = DefaultBatchWait
	}
	b := &BatchingLedger{
		inner:     inner,
		batchSize: batchSize,
		batchWait: batchWait,
		wake:      make(chan struct{}, 1),
		closeC:    make(chan struct{}),
	}
	b.wg.Add(1)
	go b.flush()
	return b
}

// Append queues the event and waits for its batch to commit.
//
// The wait does not race the caller's context: once the event is queued it
// WILL be committed (or the whole batch will fail), so reporting "failed"
// for an event that is about to land would be a lie. A context that is
// already done is rejected before the event is queued.
func (b *BatchingLedger) Append(ctx context.Context, ev Event) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	p := &pendingAppend{ev: ev, done: make(chan struct{})}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, ErrLedgerClosed
	}
	b.pending = append(b.pending, p)
	b.mu.Unlock()
	b.signal()
	<-p.done
	return p.seq, p.err
}

// Replay delegates to the inner ledger.
//
// Rows that are still queued in an unflushed batch are NOT visible here.
// The only reader of a ledger is cmd/aegis-cli/audit_verify.go, and it
// builds a PostgresLedger directly, so nothing in production reads back
// through this wrapper.
func (b *BatchingLedger) Replay(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	return b.inner.Replay(ctx, afterSeq, limit)
}

// ReplayChain delegates to the inner ledger. See Replay for the
// unflushed-batch caveat.
func (b *BatchingLedger) ReplayChain(ctx context.Context, afterSeq int64, limit int) ([]ChainRow, error) {
	return b.inner.ReplayChain(ctx, afterSeq, limit)
}

// Close stops accepting appends, drains what is queued, then closes the
// inner ledger. Nothing that was queued is lost.
func (b *BatchingLedger) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()
	close(b.closeC)
	b.wg.Wait()
	return b.inner.Close()
}

// signal nudges the flusher that work is waiting. The channel has one
// slot, so a pending nudge is enough: the flusher re-checks the queue.
func (b *BatchingLedger) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// flush is the single writer for the batched ledger.
func (b *BatchingLedger) flush() {
	defer b.wg.Done()
	for {
		batch, ok := b.collect()
		if !ok {
			return // closed and drained
		}
		b.commit(batch)
	}
}

// collect waits for work and returns the next batch to commit. ok=false
// means the ledger is closed and nothing is left.
func (b *BatchingLedger) collect() ([]*pendingAppend, bool) {
	// Phase 1: wait until at least one append is queued.
	for {
		b.mu.Lock()
		n := len(b.pending)
		closed := b.closed
		b.mu.Unlock()
		if n > 0 {
			break
		}
		if closed {
			return nil, false
		}
		select {
		case <-b.closeC:
			// Close raced us. Re-check under the lock: an append may
			// have been queued between the check and the wait.
			b.mu.Lock()
			empty := len(b.pending) == 0
			b.mu.Unlock()
			if empty {
				return nil, false
			}
		case <-b.wake:
		}
	}

	// Phase 2: let the batch fill up, but not longer than batchWait.
	// The queue only grows between phase 1 and phase 3 (this goroutine
	// is the only one that removes from it), so n is never 0 here.
	timer := time.NewTimer(b.batchWait)
	defer timer.Stop()
fill:
	for {
		b.mu.Lock()
		n := len(b.pending)
		b.mu.Unlock()
		if n >= b.batchSize {
			break fill
		}
		select {
		case <-timer.C:
			break fill
		case <-b.closeC:
			break fill
		case <-b.wake:
		}
	}

	// Phase 3: take the batch.
	b.mu.Lock()
	n := len(b.pending)
	if n > b.batchSize {
		n = b.batchSize
	}
	batch := make([]*pendingAppend, n)
	copy(batch, b.pending[:n])
	b.pending = b.pending[n:]
	b.mu.Unlock()
	return batch, true
}

// commit writes the batch in one transaction and hands every caller its
// result.
func (b *BatchingLedger) commit(batch []*pendingAppend) {
	evs := make([]Event, len(batch))
	for i, p := range batch {
		evs[i] = p.ev
	}
	// The flush runs on the flusher goroutine, so the context of the
	// request that queued the event cannot be used: Fiber reuses the
	// underlying fasthttp.RequestCtx after the handler returns.
	ctx, cancel := context.WithTimeout(context.Background(), defaultBatchTimeout)
	defer cancel()
	seqs, err := b.inner.AppendBatch(ctx, evs)
	for i, p := range batch {
		switch {
		case err != nil:
			p.err = err
		case i >= len(seqs):
			p.err = fmt.Errorf("audit: batch append returned %d seqs for %d events", len(seqs), len(batch))
		default:
			p.seq = seqs[i]
		}
		close(p.done)
	}
}

var _ Ledger = (*BatchingLedger)(nil)
