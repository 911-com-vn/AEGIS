package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	DefaultMaxConcurrentFanout = 20
	DefaultDBTimeoutMS         = 5000
)

var ErrAdmissionThrottled = errors.New("admission_throttled")

// Admission caps concurrent F19 fan-out work and bounds per-statement DB time
// (D19.10). Exceeding the cap must defer/re-enqueue, never drop a delivery.
type Admission struct {
	MaxConcurrent int
	Timeout       time.Duration
	sem           chan struct{}
	throttled     atomic.Int64
}

// NewAdmissionFromEnv reads AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT (default 20)
// and AEGIS_INTEGRATION_DB_TIMEOUT_MS (default 5000).
func NewAdmissionFromEnv() *Admission {
	max := DefaultMaxConcurrentFanout
	if raw := os.Getenv("AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			max = n
		}
	}
	ms := DefaultDBTimeoutMS
	if raw := os.Getenv("AEGIS_INTEGRATION_DB_TIMEOUT_MS"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			ms = n
		}
	}
	return NewAdmission(max, time.Duration(ms)*time.Millisecond)
}

func NewAdmission(max int, timeout time.Duration) *Admission {
	if max <= 0 {
		max = DefaultMaxConcurrentFanout
	}
	if timeout <= 0 {
		timeout = DefaultDBTimeoutMS * time.Millisecond
	}
	return &Admission{MaxConcurrent: max, Timeout: timeout, sem: make(chan struct{}, max)}
}

// Acquire takes one fan-out slot immediately; when the cap is reached it
// returns ErrAdmissionThrottled so the caller can re-enqueue with backoff.
func (a *Admission) Acquire(ctx context.Context, workspace string) (func(), error) {
	if a == nil {
		return func() {}, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case a.sem <- struct{}{}:
	default:
		a.throttled.Add(1)
		return nil, fmt.Errorf("%w: workspace=%s cap=%d", ErrAdmissionThrottled, workspace, a.MaxConcurrent)
	}
	var once atomic.Bool
	return func() {
		if once.CompareAndSwap(false, true) {
			<-a.sem
		}
	}, nil
}

// InFlight returns the current number of acquired fan-out slots.
func (a *Admission) InFlight() int {
	if a == nil {
		return 0
	}
	return len(a.sem)
}

// ThrottledCount returns the number of rejected acquisitions.
func (a *Admission) ThrottledCount() int64 {
	if a == nil {
		return 0
	}
	return a.throttled.Load()
}

// SessionStatements builds the transaction-local attribution statements
// required by D19.10. Values are strictly quoted so SET LOCAL cannot be
// injected through a webhook source or delivery id.
func (a *Admission) SessionStatements(source, id, authorityChain string) []string {
	ms := DefaultDBTimeoutMS
	if a != nil && a.Timeout > 0 {
		ms = int(a.Timeout / time.Millisecond)
		if ms <= 0 {
			ms = 1
		}
	}
	appName := "aegis:f19:" + sanitizeSessionValue(source) + ":" + sanitizeSessionValue(id)
	return []string{
		"SET LOCAL application_name = '" + quoteSQLLiteral(appName) + "'",
		"SET LOCAL aegis.authority_chain = '" + quoteSQLLiteral(sanitizeSessionValue(authorityChain)) + "'",
		fmt.Sprintf("SET LOCAL statement_timeout = %d", ms),
	}
}

func sanitizeSessionValue(s string) string {
	if len(s) > 160 {
		s = s[:160]
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '-', r == ':', r == '.', r == '/', r == ' ', r == '[', r == ']', r == '"':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func quoteSQLLiteral(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// AdmissionDB begins a transaction on a pgx pool or connection.
type AdmissionDB interface {
	Begin(context.Context) (pgx.Tx, error)
}

// BeginAttributedTx opens a tx and applies D19.10 session attribution before
// any F19 write happens. The caller owns Commit / Rollback.
func BeginAttributedTx(ctx context.Context, db AdmissionDB, a *Admission, source, id, authorityChain string) (pgx.Tx, error) {
	if db == nil {
		return nil, fmt.Errorf("attributed tx: nil db")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	for _, stmt := range a.SessionStatements(source, id, authorityChain) {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			_ = tx.Rollback(ctx)
			return nil, fmt.Errorf("attributed tx setup %q: %w", stmt, err)
		}
	}
	return tx, nil
}
