package knowledge

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DF-09: Lease-driven outbox saga runner (inspired by Dify lifecycle_saga.py).
// Claims one row in a short transaction, closes the tx before executing I/O,
// and settles state via lease-owner CAS (DIFY-DATA-03 / R41).

var ErrLifecycleLeaseLost = errors.New("knowledge_lifecycle_lease_lost")

type LifecycleCommand struct {
	ID          int64
	WorkspaceID string
	DocumentID  string
	Op          string // provision | reindex | delete | revoke
	Attempts    int
}

type LifecycleHandler func(ctx context.Context, cmd LifecycleCommand) error

type LifecycleSagaRunner struct {
	Pool    *pgxpool.Pool
	Handler LifecycleHandler
}

// DispatchOne claims at most one pending or lease-expired command, executes
// Handler outside any DB transaction, and settles the outcome via CAS.
func (r *LifecycleSagaRunner) DispatchOne(ctx context.Context, workerID string, lease time.Duration) (bool, error) {
	if r == nil || r.Pool == nil || r.Handler == nil {
		return false, nil
	}
	if lease <= 0 {
		lease = 30 * time.Second
	}
	cmd, ok, err := r.claimNext(ctx, workerID, lease)
	if err != nil || !ok {
		return false, err
	}
	execErr := r.Handler(ctx, cmd)
	if settleErr := r.settle(ctx, cmd.ID, workerID, execErr); settleErr != nil {
		return true, settleErr
	}
	return true, execErr
}

func (r *LifecycleSagaRunner) claimNext(ctx context.Context, workerID string, lease time.Duration) (LifecycleCommand, bool, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return LifecycleCommand{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cmd LifecycleCommand
	err = tx.QueryRow(ctx, `
WITH picked AS (
    SELECT id FROM knowledge_lifecycle_outbox
    WHERE status = 'pending' OR (status = 'running' AND lease_until < NOW())
    ORDER BY id ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE knowledge_lifecycle_outbox o
SET status = 'running',
    lease_owner = $1,
    lease_until = NOW() + make_interval(secs => $2),
    attempts = o.attempts + 1,
    updated_at = NOW()
FROM picked
WHERE o.id = picked.id
RETURNING o.id, o.workspace_id, o.document_id, o.op, o.attempts`,
		workerID, lease.Seconds()).Scan(&cmd.ID, &cmd.WorkspaceID, &cmd.DocumentID, &cmd.Op, &cmd.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return LifecycleCommand{}, false, nil
	}
	if err != nil {
		return LifecycleCommand{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LifecycleCommand{}, false, err
	}
	return cmd, true, nil
}

func (r *LifecycleSagaRunner) settle(ctx context.Context, id int64, workerID string, execErr error) error {
	status := "succeeded"
	lastErr := ""
	if execErr != nil {
		status = "failed"
		lastErr = execErr.Error()
		if len(lastErr) > 512 {
			lastErr = lastErr[:512]
		}
	}
	tag, err := r.Pool.Exec(ctx, `
UPDATE knowledge_lifecycle_outbox
SET status = $3,
    last_error = NULLIF($4, ''),
    lease_until = NULL,
    updated_at = NOW()
WHERE id = $1 AND lease_owner = $2 AND status = 'running'`, id, workerID, status, lastErr)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrLifecycleLeaseLost
	}
	return nil
}
