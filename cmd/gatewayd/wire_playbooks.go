package main

import (
	"context"
	"errors"
	"log"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/playbook"
	"github.com/aegis/aegis/internal/router"
)

// registerPlaybooks mounts the pages for people, and the two tools for agents.
func registerPlaybooks(app *gateway.App, factories router.FactoryStore, pool *pgxpool.Pool, runs cluster.RunStore, ledger audit.Ledger) {
	deps := router.PlaybookDeps{
		Store: playbook.New(pool), Factories: factories, Ledger: ledger,
		RunOrigin: func(ctx context.Context, runID string) (string, bool, error) { return runOrigin(ctx, pool, runs, runID) },
	}
	router.RegisterPlaybookRoutes(app.API, deps)
	router.RegisterPlaybookMCPTools(app.MCPRegistry, deps)
}

// runOrigin says for which factory a run works, "" for none, and whether it is
// part of a benchmark. A run that an agent started belongs to the same factory.
func runOrigin(ctx context.Context, pool *pgxpool.Pool, runs cluster.RunStore, runID string) (factoryID string, benchmark bool, err error) {
	line, ok := cluster.Lineage(runs, runID)
	if !ok {
		return "", false, errors.New("the origin of the run is unknown")
	}
	ids := make([]string, 0, len(line))
	for _, r := range line {
		ids = append(ids, r.RunID)
	}
	err = pool.QueryRow(ctx, `SELECT w.factory_id, w.source = 'benchmark' FROM stage_runs s JOIN work_items w ON w.id = s.work_item_id
		WHERE s.run_id = ANY($1) LIMIT 1`, ids).Scan(&factoryID, &benchmark)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return factoryID, benchmark, err
}

// playbooksFor is workitem.Config.Playbooks. Guidance is help: without it the
// run still starts, so it is read in a savepoint of the item's transaction.
func playbooksFor(pool *pgxpool.Pool) func(context.Context, workitem.WorkItem) string {
	return func(ctx context.Context, wi workitem.WorkItem) string {
		var db pages.DB = pool
		if tx, ok := workitem.TxFromContext(ctx); ok {
			db = tx
		}
		text := ""
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) (err error) {
			text, err = playbook.New(tx).Block(ctx, wi.WorkspaceID, wi.FactoryID)
			return err
		}); err != nil {
			log.Printf("gatewayd: playbooks for %s: %v", wi.ID, err)
			return ""
		}
		return text
	}
}
