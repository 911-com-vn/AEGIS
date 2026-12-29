package main

import (
	"context"
	"errors"
	"log"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

type pgNodeAffinity struct{ pool *pgxpool.Pool }

// newNodeAffinity returns nil without a database: work items need one anyway.
func newNodeAffinity(pool *pgxpool.Pool) queue.NodeAffinity {
	if pool == nil {
		return nil
	}
	return pgNodeAffinity{pool}
}

func (a pgNodeAffinity) Node(ctx context.Context, workItemID string) (string, error) {
	var node string
	err := a.pool.QueryRow(ctx, `SELECT node_id FROM work_item_nodes WHERE work_item_id = $1`, workItemID).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return node, err
}

func (a pgNodeAffinity) Bind(ctx context.Context, workItemID, nodeID string) error {
	_, err := a.pool.Exec(ctx, `INSERT INTO work_item_nodes (work_item_id, node_id) VALUES ($1, $2)
		ON CONFLICT (work_item_id) DO NOTHING`, workItemID, nodeID)
	return err
}

// Lock is held by a transaction, so it ends with the gateway that took it.
func (a pgNodeAffinity) Lock(ctx context.Context, workItemID string) (func(), error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	unlock := func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('work_item_node:' || $1, 0))`, workItemID); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// blockUnroutable ends a stage run that the work item's node cannot take, so
// the work item is blocked with the reason instead of waiting for a timeout.
func blockUnroutable(svc *workitem.Service) queue.UnroutableFunc {
	return func(ctx context.Context, task queue.DispatchTask, reason string) {
		if svc == nil {
			return
		}
		if err := svc.OnRunTerminal(ctx, task.RunID, "failed", "", nil, workitem.ErrNodeIncapable, reason); err != nil {
			log.Printf("gatewayd: unroutable run %s: %v", task.RunID, err)
		}
	}
}
