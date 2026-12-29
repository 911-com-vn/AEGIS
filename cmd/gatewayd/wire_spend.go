package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/queue"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// factorySpend applies the F20 per-member ceiling to factory runs: it refuses
// a dispatch once the ceiling is reached and records what each run cost. The
// principal is the work item's creator. Workspaces that never saved a spend
// policy are not limited.
type factorySpend struct {
	pool    *pgxpool.Pool
	checker *spendlimit.Checker
}

func newFactorySpend(pool *pgxpool.Pool, taskBudget budget.TaskBudget) *factorySpend {
	return &factorySpend{pool: pool, checker: spendlimit.NewChecker(spendlimit.NewPostgresStore(pool), taskBudget)}
}

// gate wraps the factory's enqueuer. A nil inner stays nil.
func (s *factorySpend) gate(inner queue.Enqueuer) queue.Enqueuer {
	if inner == nil {
		return nil
	}
	return &spendGate{spend: s, inner: inner}
}

type spendGate struct {
	spend *factorySpend
	inner queue.Enqueuer
}

func (g *spendGate) Enqueue(ctx context.Context, t queue.DispatchTask) (string, error) {
	configured, err := g.spend.configured(ctx, t.WorkspaceID, t.PrincipalID)
	if err != nil {
		return "", err
	}
	if configured {
		if err := g.spend.checker.Check(ctx, t.WorkspaceID, t.PrincipalID, 0); err != nil {
			return "", err
		}
	}
	return g.inner.Enqueue(ctx, t)
}

// configured matters because a missing policy reads as a limit of zero, which
// would stop every workspace that does not use this feature. A service account
// can have a limit of its own in such a workspace.
func (s *factorySpend) configured(ctx context.Context, workspaceID, principalID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM spend_pools WHERE workspace_id=$1)
		OR EXISTS(SELECT 1 FROM principal_spend_limits WHERE workspace_id=$1 AND principal_id=$2 AND principal_id LIKE 'svc\_%')`, workspaceID, principalID).Scan(&ok)
	return ok, err
}

// spendObserver records what factory runs cost. It listens beside the budget
// observer because the cost arrives on a mid-run note, not the terminal event.
type spendObserver struct {
	next   budget.RunObserver
	record func(runID string, costUSD float64)

	mu   sync.Mutex
	seen map[string]bool // runs already counted; events can be redelivered
}

// maxSeenRuns bounds spendObserver.seen.
const maxSeenRuns = 10000

func (s *factorySpend) observe(next budget.RunObserver) budget.RunObserver {
	return &spendObserver{next: next, seen: map[string]bool{},
		record: func(runID string, costUSD float64) { go s.record(runID, costUSD) }}
}

func (o *spendObserver) Observe(ev budget.RunEvent) {
	if o.next != nil {
		o.next.Observe(ev)
	}
	if ev.CostUSD <= 0 {
		return
	}
	o.mu.Lock()
	if len(o.seen) >= maxSeenRuns {
		clear(o.seen)
	}
	first := !o.seen[ev.RunID]
	o.seen[ev.RunID] = true
	o.mu.Unlock()
	if first {
		o.record(ev.RunID, ev.CostUSD)
	}
}

// record adds the cost of a run to who it ran for: the creator of its work item,
// or the service account that started the first run of its tree.
func (s *factorySpend) record(runID string, costUSD float64) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var workspaceID, principalID string
	err := s.pool.QueryRow(ctx, `SELECT w.workspace_id, w.created_by FROM stage_runs s
		JOIN work_items w ON w.id = s.work_item_id WHERE s.run_id = $1`, runID).Scan(&workspaceID, &principalID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.pool.QueryRow(ctx, `
			WITH RECURSIVE line AS (
				SELECT workspace_id, started_by, parent_run_id, 1 AS depth FROM run_state WHERE run_id = $1
				UNION ALL
				SELECT r.workspace_id, r.started_by, r.parent_run_id, line.depth + 1
				  FROM run_state r JOIN line ON r.run_id = line.parent_run_id WHERE line.depth < 20
			)
			SELECT workspace_id, started_by FROM line WHERE started_by LIKE 'svc\_%'
			UNION ALL
			SELECT workspace_id, created_by FROM improvement_proposals WHERE run_id = $1 AND created_by LIKE 'svc\_%'
			LIMIT 1`, runID).Scan(&workspaceID, &principalID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err == nil {
		err = s.checker.Record(ctx, workspaceID, principalID, costUSD)
	}
	if err != nil {
		log.Printf("gatewayd: F20 spend record %s: %v", runID, err)
	}
}
