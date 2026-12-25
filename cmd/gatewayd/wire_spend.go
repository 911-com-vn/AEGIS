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
	configured, err := g.spend.configured(ctx, t.WorkspaceID)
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
// would stop every workspace that does not use this feature.
func (s *factorySpend) configured(ctx context.Context, workspaceID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM spend_pools WHERE workspace_id=$1)`, workspaceID).Scan(&ok)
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

// record adds the cost of a factory run to its work item's creator.
func (s *factorySpend) record(runID string, costUSD float64) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var workspaceID, principalID string
	err := s.pool.QueryRow(ctx, `SELECT w.workspace_id, w.created_by FROM stage_runs s
		JOIN work_items w ON w.id = s.work_item_id WHERE s.run_id = $1`, runID).Scan(&workspaceID, &principalID)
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
