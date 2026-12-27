package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireFactoryPhases builds the F18/F19/F20 production dependencies from the
// shared Postgres pool. When AEGIS_PG_DSN is unset this is never called, so
// dev gateways mount none of these surfaces (same contract as F15–F17).
func wireFactoryPhases(
	pool *pgxpool.Pool,
	defStore *definition.PostgresStore,
	wiStore *workitem.PostgresStore,
	workItemSvc *workitem.Service,
	workerSvc *worker.Service,
	ledger audit.Ledger,
	taskBudget budget.TaskBudget,
	wiEnq queue.Enqueuer,
) (*router.EvalDeps, *router.WebhookDeps, *router.FactoryIntegrationDeps, *router.F20Deps, *router.F21Deps, automation.CronStore) {
	if pool == nil || defStore == nil {
		return nil, nil, nil, nil, nil, nil
	}
	evalDeps := wireEval(pool, defStore, workerSvc, ledger, taskBudget, wiEnq)
	webhookDeps, integrationDeps, cronStore := wireIntegration(pool, defStore, workItemSvc, ledger)
	var evalSvc *eval.Service
	if evalDeps != nil {
		evalSvc = evalDeps.Service
	}
	f20Deps := wireSelfImprove(pool, defStore, wiStore, workerSvc, evalSvc, ledger, taskBudget, wiEnq)
	f21Deps := wireWorkspace(pool, workItemSvc, ledger, wiEnq)
	return evalDeps, webhookDeps, integrationDeps, f20Deps, f21Deps, cronStore
}
