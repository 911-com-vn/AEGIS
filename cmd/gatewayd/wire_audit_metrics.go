package main

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/metrics"
)

// watchedLedger records when the audit ledger was last asked to write and when
// it last did, so that a ledger that stopped writing can raise an alert.
type watchedLedger struct {
	audit.Ledger
	ops metrics.Ops
}

func watchLedger(l audit.Ledger, ops metrics.Ops) audit.Ledger {
	now := time.Now()
	metrics.SetUnix(ops.AuditLastAttempt, now)
	metrics.SetUnix(ops.AuditLastEvent, now)
	return watchedLedger{Ledger: l, ops: ops}
}

func (w watchedLedger) Append(ctx context.Context, ev audit.Event) (int64, error) {
	// A caller that already left says nothing about the ledger.
	if ctx.Err() == nil {
		metrics.SetUnix(w.ops.AuditLastAttempt, time.Now())
	}
	seq, err := w.Ledger.Append(ctx, ev)
	if err == nil {
		metrics.SetUnix(w.ops.AuditLastEvent, time.Now())
	}
	return seq, err
}
