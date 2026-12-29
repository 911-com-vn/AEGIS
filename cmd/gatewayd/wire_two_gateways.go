package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/router"
)

// What gateways that share a Postgres, a Redis and a NATS tell each other. What
// stays per gateway is listed in docs/operations/runbook.md.

// sharedEvery bounds how long another gateway can act on old news.
const sharedEvery = time.Second

// oneGateway runs fn unless another gateway is running the same name. fn must
// find out from the database what is left to do.
func oneGateway(pool *pgxpool.Pool, name string, fn func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		// The lock ends with the transaction, and so with the gateway.
		tx, err := pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		var mine bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('gateway_tick:' || $1, 0))`, name).Scan(&mine); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if !mine {
			return nil
		}
		return fn(ctx)
	}
}

// sharedKeys are the idempotency keys of runs and approvals. Without a database
// they stay in this process.
func sharedKeys(pool *pgxpool.Pool) (idempotency.RunKeys, approval.IdempotencyStore) {
	if pool == nil {
		return nil, approval.NewInMemoryStore(24 * time.Hour)
	}
	claims := idempotency.Claims{Pool: pool}
	go every(context.Background(), time.Hour, claims.Prune)
	return idempotency.PostgresRunKeys{Claims: claims}, idempotency.PostgresResponses{Claims: claims}
}

// oncePerApproval keeps two gateways from both escalating an approval.
func oncePerApproval(pool *pgxpool.Pool, next approval.TransitionFn) approval.TransitionFn {
	if pool == nil {
		return next
	}
	return func(ctx context.Context, id string, from, to approval.Stage) {
		_, first, err := idempotency.Claims{Pool: pool}.Claim(ctx, fmt.Sprintf("escalate:%s:%v", id, to), "", 7*24*time.Hour)
		if err != nil {
			log.Printf("gatewayd: escalation of %s: %v", id, err)
		}
		if first || err != nil {
			next(ctx, id, from, to)
		}
	}
}

// sharedNodes keeps node_presence and the registry of this gateway alike.
type sharedNodes struct {
	pool   *pgxpool.Pool
	reg    *cluster.Registry
	id     string
	pushed map[string]cluster.NodeStatus
}

func newSharedNodes(pool *pgxpool.Pool, reg *cluster.Registry) *sharedNodes {
	host, _ := os.Hostname()
	s := &sharedNodes{pool: pool, reg: reg, pushed: map[string]cluster.NodeStatus{},
		id: fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())}
	reg.OnActive(func(nodeID string, active bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, `UPDATE node_presence SET active = $2 WHERE node_id = $1`, nodeID, active); err != nil {
			log.Printf("gatewayd: node %s active=%v: %v", nodeID, active, err)
		}
	})
	return s
}

func (s *sharedNodes) sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, n := range s.reg.Local() {
		had := s.pushed[n.NodeID]
		if had.LastHeartbeat.Equal(n.LastHeartbeat) && had.Online == n.Online && had.ConfirmsDispatch == n.ConfirmsDispatch &&
			had.DefaultModel == n.DefaultModel && slices.Equal(had.Labels, n.Labels) && slices.Equal(had.Models, n.Models) {
			continue
		}
		models, err := json.Marshal(append([]cluster.NodeModel{}, n.Models...))
		if err != nil {
			return err
		}
		// A node that went to another gateway is not ours any more: that one heard
		// from it later, and our tunnel closing says nothing.
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO node_presence AS p (node_id, gateway_id, online, heard_at, active, labels, models, default_model, confirms_dispatch)
			VALUES ($1, $2, $3, now() - $4::interval, $5, $6, $7, $8, $9)
			ON CONFLICT (node_id) DO UPDATE SET gateway_id = EXCLUDED.gateway_id, online = EXCLUDED.online, heard_at = EXCLUDED.heard_at,
				labels = EXCLUDED.labels, models = EXCLUDED.models, default_model = EXCLUDED.default_model,
				confirms_dispatch = EXCLUDED.confirms_dispatch
			WHERE p.gateway_id = EXCLUDED.gateway_id OR (EXCLUDED.online AND EXCLUDED.heard_at > p.heard_at)`,
			n.NodeID, s.id, n.Online, time.Since(n.LastHeartbeat), n.Active, append([]string{}, n.Labels...), models, n.DefaultModel, n.ConfirmsDispatch); err != nil {
			return fmt.Errorf("sharing node %s: %w", n.NodeID, err)
		}
		s.pushed[n.NodeID] = n
	}
	// Ages, not times: the clocks of the gateways may differ.
	rows, err := s.pool.Query(ctx, `SELECT node_id, gateway_id, online, EXTRACT(EPOCH FROM now() - heard_at)::float8, active, labels, models,
			default_model, confirms_dispatch
		FROM node_presence WHERE heard_at > now() - interval '1 day'`)
	if err != nil {
		return fmt.Errorf("reading the nodes of other gateways: %w", err)
	}
	now := time.Now()
	nodes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (n cluster.NodeStatus, err error) {
		var age float64
		err = row.Scan(&n.NodeID, &n.Gateway, &n.Online, &age, &n.Active, &n.Labels, &n.Models, &n.DefaultModel, &n.ConfirmsDispatch)
		n.LastHeartbeat = now.Add(-time.Duration(age * float64(time.Second)))
		n.Online = n.Online && age < nodeLostAfter.Seconds()
		return n, err
	})
	if err != nil {
		return fmt.Errorf("reading the nodes of other gateways: %w", err)
	}
	for _, n := range nodes {
		if n.Gateway != s.id {
			s.reg.Merge(n)
		}
		s.reg.MergeActive(n.NodeID, n.Active)
	}
	return nil
}

// orphans marks the runs orphaned whose node no gateway hears from, or that a
// node took and never began. It returns each of them to one gateway only.
func (s *sharedNodes) orphans(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.pool.Query(ctx, `
		UPDATE run_state r SET status = 'ORPHANED', updated_at = now()
		WHERE r.offered_node IS NOT NULL AND r.status IN ('QUEUED', 'RUNNING')
		  AND ((r.updated_at < now() - $1::interval AND EXISTS (SELECT 1 FROM node_presence n
		          WHERE n.node_id = r.offered_node AND n.heard_at < now() - $1::interval))
		    OR (r.status = 'QUEUED' AND r.updated_at < now() - $2::interval))
		RETURNING r.run_id`, nodeLostAfter, unheardAfter)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// runPlacements is queue.Placements.
type runPlacements struct{ pool *pgxpool.Pool }

func (p runPlacements) Node(ctx context.Context, runID string) (node string, err error) {
	err = p.pool.QueryRow(ctx, `SELECT COALESCE(offered_node, '') FROM run_state WHERE run_id = $1`, runID).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return node, err
}

func (p runPlacements) Offer(ctx context.Context, runID, nodeID string) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO run_state (run_id, status, offered_node) VALUES ($1, 'QUEUED', $2)
		ON CONFLICT (run_id) DO UPDATE SET offered_node = EXCLUDED.offered_node, updated_at = now()`, runID, nodeID)
	return err
}

func (p runPlacements) Withdraw(ctx context.Context, runID, nodeID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE run_state SET offered_node = NULL WHERE run_id = $1 AND offered_node = $2`, runID, nodeID)
	return err
}

// runsOfLiveNodes are the runs that the boot sweep must leave alone: a gateway
// hears from their node, so they are not lost, only quiet.
func runsOfLiveNodes(runs cluster.RunStore, reg *cluster.Registry, waiting map[string]bool) map[string]bool {
	recs, err := runs.ListAll()
	if err != nil {
		return waiting
	}
	if waiting == nil {
		waiting = map[string]bool{}
	}
	for _, r := range recs {
		if n, ok := reg.Get(r.NodeID); ok && n.Online {
			waiting[r.RunID] = true
		}
	}
	return waiting
}

// shareGateways starts what this gateway tells the others and hears from them.
// Without a database it returns nil: there is only this one.
func shareGateways(pool *pgxpool.Pool, reg *cluster.Registry) *sharedNodes {
	if pool == nil {
		return nil
	}
	nodes := newSharedNodes(pool, reg)
	if err := nodes.sync(context.Background()); err != nil {
		log.Printf("gatewayd: %v", err)
	}
	go every(context.Background(), sharedEvery, quietly(nodes.sync))
	go every(context.Background(), 2*sharedEvery, quietly(func(ctx context.Context) error {
		return router.RefreshSuspendedPrincipals(func() ([]string, error) {
			rows, err := pool.Query(ctx, `SELECT principal_id FROM principals WHERE suspended`)
			if err != nil {
				return nil, fmt.Errorf("reading suspended principals: %w", err)
			}
			return pgx.CollectRows(rows, pgx.RowTo[string])
		})
	}))
	log.Printf("gatewayd: nodes, suspensions and idempotency keys are shared through postgres; this gateway is %s", nodes.id)
	return nodes
}

// quietly reports an error only when it is new, for ticks that run every second.
func quietly(fn func(context.Context) error) func(context.Context) error {
	failing := false
	return func(ctx context.Context) error {
		err := fn(ctx)
		again := failing && err != nil
		failing = err != nil
		if again {
			return nil
		}
		return err
	}
}

// refreshMCPServers takes over the MCP servers that were set on another gateway.
func refreshMCPServers(ctx context.Context, reg *router.MCPServerRegistry, db *router.OpsPGStore) {
	if db == nil {
		return
	}
	go every(ctx, 5*sharedEvery, quietly(func(ctx context.Context) error {
		return reg.Refresh(func() ([]router.MCPServerSpec, error) { return db.ListMCPServers(ctx) })
	}))
}
