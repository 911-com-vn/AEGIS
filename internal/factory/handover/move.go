package handover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"

	"github.com/aegis/aegis/internal/factory/workitem"
)

const (
	// stopEvery is how often a node is asked again, and how long the ordinary
	// cancel has to work before it is asked for the first time.
	stopEvery = 20 * time.Second
	// stopFor is how long a node that never answers is asked.
	stopFor = 7 * 24 * time.Hour
)

// Binding is where a work item runs.
type Binding struct {
	NodeID     string    `json:"node_id"`
	Generation int64     `json:"generation"`
	BoundAt    time.Time `json:"bound_at"`
	Labels     []string  `json:"labels"`
	Engine     string    `json:"engine"`
	Stays      string    `json:"stays_because,omitempty"`
}

// Binding returns nil for an item that no node has yet.
func (s *Service) Binding(ctx context.Context, workItemID string) (*Binding, error) {
	return binding(ctx, s.Pool, workItemID, "")
}

func binding(ctx context.Context, q querier, workItemID, lock string) (*Binding, error) {
	var b Binding
	err := q.QueryRow(ctx, `SELECT node_id, generation, bound_at, labels, engine, stays_because FROM work_item_nodes WHERE work_item_id = $1 `+lock, workItemID).
		Scan(&b.NodeID, &b.Generation, &b.BoundAt, &b.Labels, &b.Engine, &b.Stays)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &b, err
}

// Order is one move of a work item.
type Order struct {
	WorkItemID string
	To         string // empty: any node that fits
	From       int64  // the generation the caller looked at; 0: whatever it is
	By         string
	ByType     string // human or system
	Why        string
}

// Move binds an item to another node and starts its interrupted runs there. All
// of it is one transaction. ErrStays says why it cannot be done.
func (s *Service) Move(ctx context.Context, o Order) (Binding, error) {
	var now Binding
	var lost []workitem.StageRun
	workspace := ""
	err := s.Items.Relocate(ctx, o.WorkItemID, o.ByType, o.By, func(ctx context.Context, wi workitem.WorkItem, runs []workitem.StageRun) (workitem.Relocation, error) {
		lost, workspace = nil, wi.WorkspaceID
		tx, ok := workitem.TxFromContext(ctx)
		if !ok {
			return workitem.Relocation{}, errors.New("handover: no transaction")
		}
		b, err := binding(ctx, tx, wi.ID, "FOR UPDATE")
		if err != nil {
			return workitem.Relocation{}, err
		}
		if b == nil {
			return workitem.Relocation{}, stays("no node has it yet")
		}
		if o.From != 0 && b.Generation != o.From {
			return workitem.Relocation{}, stays("it has moved meanwhile")
		}
		to := o.To
		if to == "" {
			if to, err = s.Pick(ctx, b.Labels, b.Engine, b.NodeID); err != nil {
				return workitem.Relocation{}, stays("no other node can take it: %v", err)
			}
		} else if to == b.NodeID {
			return workitem.Relocation{}, stays("it is already there")
		} else if !s.Fits(to, b.Labels, b.Engine) {
			return workitem.Relocation{}, stays("node %s is away or cannot run engine %q with labels %v", to, b.Engine, b.Labels)
		}
		// Every run whose files may be needed there has to be in a checkpoint.
		base, needed := workitem.FilesFrom(runs)
		if base != nil {
			needed = append(needed, *base)
		}
		for _, r := range needed {
			if _, err := s.stored(ctx, tx, r); err != nil {
				return workitem.Relocation{}, err
			}
		}
		now = Binding{NodeID: to, Generation: b.Generation + 1, BoundAt: time.Now().UTC(), Labels: b.Labels, Engine: b.Engine}
		if _, err := tx.Exec(ctx, `UPDATE work_item_nodes SET node_id = $2, generation = $3, bound_at = $4, stays_because = '' WHERE work_item_id = $1`,
			wi.ID, now.NodeID, now.Generation, now.BoundAt); err != nil {
			return workitem.Relocation{}, err
		}
		// A run that no node has yet goes on waiting, and is sent to the new one.
		last := ""
		for _, r := range workitem.LiveRuns(runs) {
			if r.Kind != workitem.KindStage {
				continue
			}
			if at, err := nodeOf(ctx, tx, r.RunID); err != nil {
				return workitem.Relocation{}, err
			} else if at != "" {
				lost, last = append(lost, r), r.RunID
				if err := beginStop(ctx, tx, wi, r.RunID, b.NodeID, now.Generation); err != nil {
					return workitem.Relocation{}, err
				}
			}
		}
		if last == "" && len(runs) > 0 {
			// Nothing to stop, but the old node still has the checkout.
			if err := beginStop(ctx, tx, wi, runs[len(runs)-1].RunID, b.NodeID, now.Generation); err != nil {
				return workitem.Relocation{}, err
			}
		}
		payload := map[string]any{"from_node": b.NodeID, "to_node": to, "generation": now.Generation, "why": o.Why, "runs_started_again": len(lost)}
		if base != nil {
			payload["restored_from"] = base.ID
			payload["restored_stage"] = base.Stage
		}
		return workitem.Relocation{Lost: lost, Why: fmt.Sprintf("node %s: %s; the work item goes on at %s", b.NodeID, o.Why, to), Event: "work_item.moved", Payload: payload}, nil
	})
	if err != nil {
		return Binding{}, err
	}
	log.Printf("handover: %s moved to %s (generation %d): %s", o.WorkItemID, now.NodeID, now.Generation, o.Why)
	s.tellLost(ctx, workspace, lost, o.Why)
	return now, nil
}

func (s *Service) tellLost(ctx context.Context, workspaceID string, lost []workitem.StageRun, why string) {
	if s.OnLost == nil {
		return
	}
	for _, r := range lost {
		s.OnLost(ctx, workspaceID, r, why)
	}
}

func nodeOf(ctx context.Context, q querier, runID string) (string, error) {
	var node string
	err := q.QueryRow(ctx, `SELECT COALESCE(node_id, '') FROM run_state WHERE run_id = $1`, runID).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return node, err
}

func beginStop(ctx context.Context, tx pgx.Tx, wi workitem.WorkItem, runID, nodeID string, generation int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO run_stops (run_id, workspace_id, node_id, work_item_id, generation) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (run_id) DO UPDATE SET node_id = EXCLUDED.node_id, work_item_id = EXCLUDED.work_item_id, generation = EXCLUDED.generation,
			began_at = now(), next_ask_at = now(), finished_at = NULL, outcome = ''`, runID, wi.WorkspaceID, nodeID, wi.ID, generation)
	return err
}

// Cancelled records that the node of a run was told to stop it. A run that no
// node has needs no stop.
func (s *Service) Cancelled(ctx context.Context, workspaceID, runID string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO run_stops (run_id, workspace_id, node_id, next_ask_at)
		SELECT run_id, $2, node_id, now() + $3::interval FROM run_state WHERE run_id = $1 AND node_id <> ''
		ON CONFLICT (run_id) DO NOTHING`, runID, workspaceID, stopEvery)
	return err
}

type openStop struct {
	runID, node, item string
	generation        int64
	began             time.Time
}

// AskStops asks the nodes of unfinished stops whether the run is gone.
func (s *Service) AskStops(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `UPDATE run_stops SET next_ask_at = now() + $1::interval
		WHERE run_id IN (SELECT run_id FROM run_stops WHERE finished_at IS NULL AND next_ask_at <= now() ORDER BY next_ask_at LIMIT 50 FOR UPDATE SKIP LOCKED)
		RETURNING run_id, node_id, work_item_id, generation, began_at`, stopEvery)
	if err != nil {
		return err
	}
	open, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (o openStop, err error) {
		return o, row.Scan(&o.runID, &o.node, &o.item, &o.generation, &o.began)
	})
	if err != nil {
		return err
	}
	var errs []error
	silent := map[string]bool{}
	for _, o := range open {
		outcome := ""
		if !silent[o.node] {
			gone, answered := s.askStop(ctx, o)
			silent[o.node] = !answered
			if gone {
				outcome = "gone"
			}
		}
		if outcome == "" && time.Since(o.began) > stopFor {
			outcome = "node_never_returned"
		}
		if outcome == "" {
			continue
		}
		_, err := s.Pool.Exec(ctx, `UPDATE run_stops SET finished_at = now(), outcome = $2 WHERE run_id = $1 AND began_at = $3`, o.runID, outcome, o.began)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s *Service) askStop(ctx context.Context, o openStop) (gone, answered bool) {
	req := map[string]any{"run_id": o.runID}
	if o.item != "" {
		req["work_item_id"], req["generation"] = o.item, o.generation
	}
	body, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	msg, err := s.NATS.RequestWithContext(ctx, "aegis.v1.node."+o.node+".stop", body)
	if err != nil {
		return false, false // away; asked again later
	}
	var a struct{ State, Error string }
	if err := json.Unmarshal(msg.Data, &a); err != nil || a.Error != "" {
		log.Printf("handover: node %s cannot stop run %s: %s%v", o.node, o.runID, a.Error, err)
	}
	return a.State == "gone", true
}

// Seen records which nodes this gateway sees.
func (s *Service) Seen(ctx context.Context) error {
	online := s.Online()
	if len(online) == 0 {
		return nil
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO node_presence (node_id, seen_at) SELECT unnest($1::text[]), now()
		ON CONFLICT (node_id) DO UPDATE SET seen_at = now()`, online)
	return err
}

type strandedRun struct {
	item, node, engine string
	generation         int64
	foreman            bool
	labels             []string
}

// MoveStranded moves the items that have a run at a node which has been away
// for LostAfter.
func (s *Service) MoveStranded(ctx context.Context) error {
	s.init()
	// While no gateway ran, nobody saw the nodes.
	if s.LostAfter <= 0 || time.Since(s.started) < s.LostAfter {
		return nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT n.work_item_id, n.node_id, n.generation, n.labels, n.engine, false
		FROM work_item_nodes n JOIN work_items w ON w.id = n.work_item_id LEFT JOIN node_presence p ON p.node_id = n.node_id
		WHERE w.state = 'running' AND COALESCE(p.seen_at, n.bound_at) < now() - $1::interval
		  AND EXISTS (SELECT 1 FROM stage_runs r WHERE r.work_item_id = n.work_item_id AND r.kind = 'stage' AND r.state IN ('queued', 'running'))
		UNION ALL
		SELECT r.work_item_id, rs.node_id, 0, '{}', COALESCE(rs.engine, ''), true
		FROM stage_runs r JOIN work_items w ON w.id = r.work_item_id JOIN run_state rs ON rs.run_id = r.run_id JOIN node_presence p ON p.node_id = rs.node_id
		WHERE w.state = 'running' AND r.kind = 'foreman_turn' AND r.state IN ('queued', 'running') AND p.seen_at < now() - $1::interval
		LIMIT 100`, s.LostAfter)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r strandedRun, err error) {
		return r, row.Scan(&r.item, &r.node, &r.generation, &r.labels, &r.engine, &r.foreman)
	})
	if err != nil {
		return err
	}
	why := fmt.Sprintf("away for more than %s", s.LostAfter)
	var errs []error
	for _, r := range all {
		if r.foreman {
			err = s.foremanAgain(ctx, r, why)
		} else {
			_, err = s.Move(ctx, Order{WorkItemID: r.item, From: r.generation, By: "system:handover", ByType: "system", Why: why})
		}
		if errors.Is(err, ErrStays) {
			err = s.sayStays(ctx, r, err)
		}
		if err != nil && !errors.Is(err, workitem.ErrWorkItemTerminal) {
			errs = append(errs, fmt.Errorf("%s: %w", r.item, err))
		}
	}
	return errors.Join(errs...)
}

// foremanAgain starts a lost foreman turn again. It holds no files, so the queue
// may give it to any node.
func (s *Service) foremanAgain(ctx context.Context, at strandedRun, why string) error {
	if _, err := s.Pick(ctx, nil, at.engine, at.node); err != nil {
		return nil // nowhere to go; the turn ends by its timeout as before
	}
	var lost []workitem.StageRun
	workspace := ""
	err := s.Items.Relocate(ctx, at.item, "system", "system:handover", func(ctx context.Context, wi workitem.WorkItem, runs []workitem.StageRun) (workitem.Relocation, error) {
		lost, workspace = nil, wi.WorkspaceID
		tx, _ := workitem.TxFromContext(ctx)
		for _, r := range workitem.LiveRuns(runs) {
			if r.Kind != workitem.KindForemanTurn {
				continue
			}
			node, err := nodeOf(ctx, tx, r.RunID)
			if err != nil {
				return workitem.Relocation{}, err
			}
			if node != at.node {
				continue
			}
			lost = append(lost, r)
			if _, err := tx.Exec(ctx, `INSERT INTO run_stops (run_id, workspace_id, node_id) VALUES ($1, $2, $3) ON CONFLICT (run_id) DO NOTHING`, r.RunID, wi.WorkspaceID, node); err != nil {
				return workitem.Relocation{}, err
			}
		}
		return workitem.Relocation{Lost: lost, Why: "node " + at.node + ": " + why}, nil
	})
	if err == nil {
		s.tellLost(ctx, workspace, lost, why)
	}
	return err
}

// sayStays tells once on the item why it waits for its node.
func (s *Service) sayStays(ctx context.Context, r strandedRun, why error) error {
	text := clip(why.Error())
	tag, err := s.Pool.Exec(ctx, `UPDATE work_item_nodes SET stays_because = $3 WHERE work_item_id = $1 AND generation = $2 AND stays_because <> $3`, r.item, r.generation, text)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	log.Printf("handover: %s waits for node %s: %v", r.item, r.node, why)
	return s.Items.Relocate(ctx, r.item, "system", "system:handover", func(context.Context, workitem.WorkItem, []workitem.StageRun) (workitem.Relocation, error) {
		return workitem.Relocation{Why: text, Event: "work_item.stays", Payload: map[string]any{"node": r.node, "why": text}}, nil
	})
}

// Run does the work of the service until ctx ends. Each step can be repeated, and
// by several gateways at once.
func (s *Service) Run(ctx context.Context) {
	s.init()
	sub, err := s.NATS.Subscribe("aegis.v1.node.*.checkpoint", func(m *nats.Msg) {
		parts := strings.Split(m.Subject, ".")
		if a := s.Serve(ctx, parts[3], m.Data); a != nil {
			_ = m.Respond(a)
		}
	})
	if err != nil {
		log.Printf("handover: nodes cannot fetch checkpoints: %v", err)
	} else {
		defer func() { _ = sub.Unsubscribe() }()
	}
	go loop(ctx, 5*time.Second, s.wake, s.FetchPending)
	go loop(ctx, 5*time.Second, nil, s.AskStops)
	go loop(ctx, time.Hour, nil, s.Purge)
	loop(ctx, 10*time.Second, nil, func(ctx context.Context) error {
		if err := s.Seen(ctx); err != nil {
			return err
		}
		return s.MoveStranded(ctx)
	})
}

func loop(ctx context.Context, every time.Duration, wake <-chan struct{}, fn func(context.Context) error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			log.Printf("handover: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-t.C:
		}
	}
}
