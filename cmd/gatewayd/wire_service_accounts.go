package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/serviceaccount"
	"github.com/jackc/pgx/v5/pgxpool"
)

// serviceAccounts checks service accounts wherever work starts. A nil one, of a
// gateway without Postgres, knows none.
type serviceAccounts struct {
	store *serviceaccount.Store
	spend *factorySpend
	runs  cluster.RunStore
}

func newServiceAccounts(pool *pgxpool.Pool, spend *factorySpend, runs cluster.RunStore) *serviceAccounts {
	store := &serviceaccount.Store{Pool: pool}
	router.WorkItemFactoryHook = store.WorkItemFactory
	return &serviceAccounts{store: store, spend: spend, runs: runs}
}

func (a *serviceAccounts) accounts() *serviceaccount.Store {
	if a == nil {
		return nil
	}
	return a.store
}

// bind makes the factory's unattended work run as the accounts named for it.
func (a *serviceAccounts) bind(cfg workitem.Config) workitem.Config {
	cfg.RunsAs, cfg.PrincipalBlocked = a.store.RunsAs, a.blocked
	return cfg
}

// blocked says why no work may run for a principal, or "".
func (a *serviceAccounts) blocked(ctx context.Context, principalID string) (string, error) {
	if a == nil || !serviceaccount.IsID(principalID) {
		return "", nil
	}
	return a.store.Blocked(ctx, principalID)
}

// guard is the last check, when a queued run is about to go to a node.
func (a *serviceAccounts) guard(ctx context.Context, principalID string) error {
	if router.IsPrincipalSuspended(principalID) {
		return queue.ErrPrincipalSuspended
	}
	why, err := a.blocked(ctx, principalID)
	if err != nil {
		return fmt.Errorf("%w: %w", queue.ErrPrincipalUnchecked, err)
	}
	if why != "" {
		return fmt.Errorf("%w: %s", queue.ErrPrincipalSuspended, why)
	}
	if serviceaccount.IsID(principalID) {
		if err := a.store.Used(ctx, principalID); err != nil {
			log.Printf("gatewayd: last use of %s: %v", principalID, err)
		}
	}
	return nil
}

// enqueuer checks work before it is queued, for the runs that no work item
// stands behind: automations of a workspace, and runs that an account asked for.
func (a *serviceAccounts) enqueuer(inner queue.Enqueuer) queue.Enqueuer {
	if a == nil || inner == nil {
		return inner
	}
	return accountEnqueuer{accounts: a, inner: inner, limited: a.spend.gate(inner)}
}

type accountEnqueuer struct {
	accounts       *serviceAccounts
	inner, limited queue.Enqueuer
}

func (e accountEnqueuer) Enqueue(ctx context.Context, t queue.DispatchTask) (string, error) {
	automationID, isAutomation := strings.CutPrefix(t.TaskID, "auto:")
	if _, asked := t.Context["followup_of_run_id"]; asked {
		isAutomation = false // a person went on with it
	}
	if isAutomation {
		id, err := e.accounts.store.RunsAs(ctx, "", automationID)
		if err != nil {
			return "", err
		}
		if id != "" {
			t.PrincipalID = id
		}
	}
	if !serviceaccount.IsID(t.PrincipalID) {
		return e.inner.Enqueue(ctx, t)
	}
	err := e.accounts.guard(ctx, t.PrincipalID)
	if err == nil && isAutomation {
		// Its cost is counted by who started it.
		now := time.Now().UTC()
		e.accounts.runs.SetRecord(cluster.RunRecord{RunID: t.RunID, TaskID: t.TaskID, WorkspaceID: t.WorkspaceID, Status: cluster.RunQueued,
			Lane: t.Lane, StartedBy: t.PrincipalID, Engine: t.Engine, CreatedAt: now, UpdatedAt: now})
	}
	var id string
	if err == nil {
		if id, err = e.limited.Enqueue(ctx, t); errors.Is(err, spendlimit.ErrSpendLimitExceeded) {
			err = fmt.Errorf("%w: %w", queue.ErrPrincipalSuspended, err)
		}
		if err != nil && isAutomation {
			e.accounts.runs.SetRecord(cluster.RunRecord{RunID: t.RunID, TaskID: t.TaskID, WorkspaceID: t.WorkspaceID, Status: cluster.RunFailed})
		}
	}
	if isAutomation {
		e.accounts.report(ctx, automationID, err)
	}
	return id, err
}

// report shows on the automation why it does not run.
func (a *serviceAccounts) report(ctx context.Context, automationID string, err error) {
	status, detail := "published", ""
	if err != nil {
		status, detail = "blocked", err.Error()
	}
	if _, derr := a.store.Pool.Exec(ctx, `UPDATE automations SET last_status = $2, last_error = NULLIF($3, '') WHERE id = $1`, automationID, status, detail); derr != nil {
		log.Printf("gatewayd: status of automation %s: %v", automationID, derr)
	}
}

// improver is who an automatic improvement of a factory runs as.
func (a *serviceAccounts) improver(ctx context.Context, factoryID string) (string, error) {
	id, err := a.store.RunsAs(ctx, factoryID, "")
	if err != nil || id == "" {
		return "system:self_improvement", err
	}
	why, err := a.blocked(ctx, id)
	if err == nil && why != "" {
		err = errors.New(why)
	}
	return id, err
}
