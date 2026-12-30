package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/router"
)

// How long another gateway may take to apply a changed rule.
const authzReloadEvery = 5 * time.Second

type pgAuthzRules struct{ pool *pgxpool.Pool }

// ListRules returns the rules of a workspace, or of all when it is empty.
func (s pgAuthzRules) ListRules(ctx context.Context, workspaceID string) ([]router.AuthzRule, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if workspaceID != "" {
		rows, err = s.pool.Query(ctx, `SELECT id, workspace_id, subject, resource_type, resource_id, action, created_by, created_at
			FROM authz_rules WHERE workspace_id = $1 ORDER BY created_at, id`, workspaceID)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT id, workspace_id, subject, resource_type, resource_id, action, created_by, created_at
			FROM authz_rules ORDER BY created_at, id`)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[router.AuthzRule])
}

func (s pgAuthzRules) AddRule(ctx context.Context, r router.AuthzRule) (router.AuthzRule, error) {
	err := s.pool.QueryRow(ctx, `INSERT INTO authz_rules (id, workspace_id, subject, resource_type, resource_id, action, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (workspace_id, subject, resource_type, resource_id, action) DO UPDATE SET subject = EXCLUDED.subject
		RETURNING id, created_by, created_at`,
		r.ID, r.WorkspaceID, r.Subject, r.ResourceType, r.ResourceID, r.Action, r.CreatedBy).Scan(&r.ID, &r.CreatedBy, &r.CreatedAt)
	return r, err
}

func (s pgAuthzRules) DeleteRule(ctx context.Context, workspaceID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM authz_rules WHERE workspace_id = $1 AND id = $2`, workspaceID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return router.ErrAuthzRuleNotFound
	}
	return err
}

var ownerQueries = map[string]string{
	"factory":       `SELECT workspace_id, id FROM factories WHERE id = $1`,
	"work-item":     `SELECT workspace_id, factory_id FROM work_items WHERE id = $1`,
	"artifact":      `SELECT workspace_id, factory_id FROM artifacts WHERE id = $1`,
	"improvement":   `SELECT workspace_id, factory_id FROM improvement_proposals WHERE id = $1`,
	"benchmark-run": `SELECT workspace_id, factory_id FROM benchmark_runs WHERE id = $1`,
	"run": `SELECT w.workspace_id, w.factory_id FROM stage_runs s JOIN work_items w ON w.id = s.work_item_id
		WHERE s.run_id = $1 LIMIT 1`,
}

// wireAuthz turns on the deny rules (AG-22) and keeps them up to date.
func wireAuthz(ctx context.Context, app *gateway.App, pool *pgxpool.Pool, runs cluster.RunStore) {
	if pool == nil {
		return
	}
	store := pgAuthzRules{pool}
	engine := authz.NewNativePolicyEngine("")
	failing := false
	reload := func(ctx context.Context) {
		rules, err := store.ListRules(ctx, "")
		if err != nil {
			// The rules read last stay in force.
			if !failing {
				log.Printf("gatewayd: deny rules cannot be read: %v", err)
			}
			failing = true
			return
		}
		failing = false
		loaded := make([]authz.ScopeRule, len(rules))
		for i, r := range rules {
			loaded[i] = r.ScopeRule()
		}
		engine.SetRules(loaded)
	}
	reload(ctx)
	go func() {
		t := time.NewTicker(authzReloadEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				reload(ctx)
			}
		}
	}()
	router.DefaultPolicyEngine = engine
	router.ResourceOwnerHook = func(ctx context.Context, kind, id string) (router.ResourceOwner, error) {
		var o router.ResourceOwner
		q, ok := ownerQueries[kind]
		if !ok {
			return o, nil
		}
		err := pool.QueryRow(ctx, q, id).Scan(&o.WorkspaceID, &o.FactoryID)
		if errors.Is(err, pgx.ErrNoRows) {
			// A run outside a factory has only rules of its own.
			if kind == "run" {
				if runs != nil {
					if rec, ok := runs.Record(id); ok {
						o.WorkspaceID = rec.WorkspaceID
					}
				}
				return o, nil
			}
			return o, nil
		}
		return o, err
	}
	router.RunFactoriesHook = func(ctx context.Context, runIDs []string) (map[string]string, error) {
		rows, err := pool.Query(ctx, `SELECT s.run_id, w.factory_id FROM stage_runs s JOIN work_items w ON w.id = s.work_item_id
			WHERE s.run_id = ANY($1)`, runIDs)
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		var runID, factoryID string
		_, err = pgx.ForEachRow(rows, []any{&runID, &factoryID}, func() error { out[runID] = factoryID; return nil })
		return out, err
	}
	router.RegisterAuthzRuleRoutes(app.API, store, engine.Mode, reload)
}
