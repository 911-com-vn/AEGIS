// Package handover lets a work item go on at another node when its own is lost
// (AG-13, AG-14).
//
// After each stage the gateway fetches the files of the item from its node and
// keeps them as a checkpoint. When the node has been away for long, the item is
// bound to another one with a higher generation, and the interrupted stage
// starts there again from the last checkpoint. Results that carry an older
// generation are not taken, and the old node is asked until it confirms that
// nothing of the run is left.
package handover

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"

	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

var (
	// ErrStays is why a work item cannot move now.
	ErrStays = errors.New("the work item stays at its node")
	// ErrMovedAway means that the item is bound to another node by now.
	ErrMovedAway = errors.New("the work item is at another node")
)

func stays(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrStays, fmt.Sprintf(format, args...))
}

// Checkpoint is what a node has to know to fetch and check an archive.
type Checkpoint struct {
	SHA256     string `json:"sha256"`
	BaseSHA    string `json:"base_sha"`
	CommitSHA  string `json:"commit_sha"`
	TreeSHA    string `json:"tree_sha"`
	StageRunID string `json:"stage_run_id"`
}

// Placement goes to the node with a run (context.placement).
type Placement struct {
	Generation int64       `json:"generation"`
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
	// Missing says why there is no checkpoint although stages have ended. A node
	// without the checkout must then not begin with a clean one.
	Missing string `json:"missing,omitempty"`
}

// Items is the part of workitem.Service that moves an item.
type Items interface {
	Relocate(ctx context.Context, id, actorType, actorID string, decide func(context.Context, workitem.WorkItem, []workitem.StageRun) (workitem.Relocation, error)) error
}

// Service keeps the checkpoints and moves work items.
type Service struct {
	Pool *pgxpool.Pool
	Runs interface {
		ListStageRuns(ctx context.Context, workItemID string) ([]workitem.StageRun, error)
	}
	Items  Items
	Blobs  artifact.BlobStore
	NATS   *nats.Conn
	GitHub *github.Client // nil without a token
	// LostAfter is how long a node may be away. 0: items move only by hand.
	LostAfter time.Duration
	// Keep is how long checkpoints are kept after the item has ended.
	Keep time.Duration
	// Online are the nodes that this gateway sees.
	Online func() []string
	// Pick finds a node, other than except, for a run that needs these.
	Pick func(ctx context.Context, labels []string, engine, except string) (string, error)
	// Fits reports whether a named node can take such a run now.
	Fits func(nodeID string, labels []string, engine string) bool
	// OnLost is told, after the move, about each run that ended with it.
	OnLost func(ctx context.Context, workspaceID string, run workitem.StageRun, why string)

	started time.Time
	wake    chan struct{}
}

func (s *Service) init() {
	if s.wake == nil {
		s.started, s.wake = time.Now(), make(chan struct{}, 1)
	}
}

// Placement tells what a node has to know about the item of a run that is about
// to be sent to it.
func (s *Service) Placement(ctx context.Context, workItemID, nodeID string) (Placement, error) {
	p := Placement{Generation: 1}
	var bound string
	err := s.Pool.QueryRow(ctx, `SELECT node_id, generation FROM work_item_nodes WHERE work_item_id = $1`, workItemID).Scan(&bound, &p.Generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil // its first run
	}
	if err != nil {
		return p, err
	}
	if bound != nodeID {
		return p, fmt.Errorf("%w: %s", ErrMovedAway, bound)
	}
	runs, err := s.Runs.ListStageRuns(ctx, workItemID)
	if err != nil {
		return p, err
	}
	base, _ := workitem.FilesFrom(runs)
	if base == nil {
		return p, nil
	}
	cp, err := s.stored(ctx, s.Pool, *base)
	switch {
	case err == nil:
		p.Checkpoint = &cp
	case !errors.Is(err, ErrStays):
		return p, err
	case p.Generation > 1:
		p.Missing = err.Error()
	}
	return p, nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// stored is the checkpoint of a run, or ErrStays with the reason why there is none.
func (s *Service) stored(ctx context.Context, q querier, r workitem.StageRun) (Checkpoint, error) {
	c := Checkpoint{StageRunID: r.ID}
	var state, reason string
	err := q.QueryRow(ctx, `SELECT sha256, base_sha, commit_sha, tree_sha, state, reason FROM work_item_checkpoints WHERE stage_run_id = $1`, r.ID).
		Scan(&c.SHA256, &c.BaseSHA, &c.CommitSHA, &c.TreeSHA, &state, &reason)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return c, stays("the node made no checkpoint after stage %q", r.Stage)
	case err != nil:
		return c, err
	case state == "pending":
		return c, stays("the checkpoint after stage %q was not fetched before the node was lost", r.Stage)
	case state == "refused":
		return c, stays("the files after stage %q are not in a checkpoint: %s", r.Stage, reason)
	}
	return c, nil
}

// Placed records where a run went, and what it needed of the node.
func (s *Service) Placed(ctx context.Context, workItemID, nodeID string, labels []string, engine string) error {
	if labels == nil {
		labels = []string{}
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO work_item_nodes (work_item_id, node_id, labels, engine) VALUES ($1, $2, $3, $4)
		ON CONFLICT (work_item_id) DO UPDATE SET labels = EXCLUDED.labels, engine = EXCLUDED.engine, stays_because = ''
		WHERE work_item_nodes.node_id = EXCLUDED.node_id`, workItemID, nodeID, labels, engine)
	return err
}

// Stale reports whether a message about a run comes from a node, or a time,
// before the work item moved. Runs of items that never moved are not looked at
// closely: older nodes do not send a generation.
func (s *Service) Stale(ctx context.Context, runID, nodeID string, generation int64) (bool, error) {
	var bound string
	var now int64
	err := s.Pool.QueryRow(ctx, `SELECT n.node_id, n.generation FROM stage_runs r JOIN work_item_nodes n ON n.work_item_id = r.work_item_id
		WHERE r.run_id = $1 AND r.kind = 'stage' AND n.generation > 1`, runID).Scan(&bound, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && (generation != now || nodeID != bound), err
}

// Report is what a node says about the files at the end of a run.
type Report struct {
	Repository string `json:"repository"`
	BaseSHA    string `json:"base_sha"`
	CommitSHA  string `json:"commit_sha"`
	TreeSHA    string `json:"tree_sha"`
	Error      string `json:"error"`
}

// Reported records the checkpoint that a node made, to be fetched at once. Call
// it before the run is recorded as ended, so that no later stage is dispatched
// without it.
func (s *Service) Reported(ctx context.Context, runID, nodeID string, r Report) error {
	state := "pending"
	if r.Error != "" {
		state = "refused"
	}
	tag, err := s.Pool.Exec(ctx, `INSERT INTO work_item_checkpoints (stage_run_id, work_item_id, node_id, repository, base_sha, commit_sha, tree_sha, state, reason)
		SELECT id, work_item_id, $2, $3, $4, $5, $6, $7, $8 FROM stage_runs WHERE run_id = $1 AND kind = 'stage' AND state IN ('queued', 'running')
		ON CONFLICT (stage_run_id) DO NOTHING`, runID, nodeID, r.Repository, r.BaseSHA, r.CommitSHA, r.TreeSHA, state, clip(r.Error))
	if err == nil && tag.RowsAffected() > 0 && state == "pending" {
		s.init()
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return err
}

// fetchTries spans about a day: the node may be cut off for a while.
const fetchTries = 25

type pendingFetch struct {
	stageRunID, workspaceID, factoryID, node string
	row                                      publish.Row
	attempts                                 int
}

// FetchPending gets the archives that nodes have ready.
func (s *Service) FetchPending(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `UPDATE work_item_checkpoints c SET attempts = attempts + 1,
			next_try_at = now() + make_interval(secs => LEAST(5 * power(2, attempts), 3600))
		WHERE stage_run_id IN (SELECT stage_run_id FROM work_item_checkpoints WHERE state = 'pending' AND next_try_at <= now()
			ORDER BY next_try_at LIMIT 10 FOR UPDATE SKIP LOCKED)
		RETURNING stage_run_id, node_id, work_item_id, repository, base_sha, commit_sha, tree_sha, attempts`)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p pendingFetch, err error) {
		err = row.Scan(&p.stageRunID, &p.node, &p.row.WorkItemID, &p.row.Repo, &p.row.BaseSHA, &p.row.CommitSHA, &p.row.TreeSHA, &p.attempts)
		return p, err
	})
	var errs []error
	for _, p := range all {
		packed, c, err := publish.NATSFetcher{Conn: s.NATS}.Checkpoint(ctx, p.node, p.row)
		if err == nil {
			err = publish.CheckCheckpoint(ctx, s.GitHub, c, p.row)
		}
		sum := ""
		if err == nil {
			h := sha256.Sum256(packed)
			sum = hex.EncodeToString(h[:])
			err = s.Blobs.Put(ctx, sum, packed)
		}
		switch {
		case err == nil:
			_, err = s.Pool.Exec(ctx, `UPDATE work_item_checkpoints SET state = 'stored', reason = '', sha256 = $2, size_bytes = $3 WHERE stage_run_id = $1`, p.stageRunID, sum, len(packed))
		case publish.IsRefusal(err) || p.attempts >= fetchTries:
			log.Printf("handover: no checkpoint of %s after %s: %v", p.row.WorkItemID, p.stageRunID, err)
			_, err = s.Pool.Exec(ctx, `UPDATE work_item_checkpoints SET state = 'refused', reason = $2 WHERE stage_run_id = $1`, p.stageRunID, clip(err.Error()))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("checkpoint of %s: %w", p.row.WorkItemID, err))
		}
	}
	return errors.Join(append(errs, err)...)
}

func clip(s string) string {
	if len(s) > 500 {
		s = s[:500]
	}
	return toValid(s)
}

func toValid(s string) string { return string(bytes.ToValidUTF8([]byte(s), nil)) }

// Archive reads a stored archive.
func (s *Service) Archive(ctx context.Context, sha string) ([]byte, error) {
	r, err := s.Blobs.Get(ctx, sha)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// Published is publish.StoredFirst.Stored.
func (s *Service) Published(ctx context.Context, row publish.Row) ([]byte, error) {
	var sha string
	err := s.Pool.QueryRow(ctx, `SELECT sha256 FROM work_item_checkpoints WHERE work_item_id = $1 AND commit_sha = $2 AND repository = $3 AND state = 'stored' LIMIT 1`,
		row.WorkItemID, row.CommitSHA, row.Repo).Scan(&sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := s.Archive(ctx, sha)
	if errors.Is(err, artifact.ErrNotFound) {
		return nil, nil // on the disk of another gateway
	}
	return data, err
}

// Holds is publish.StoredFirst.Holds.
func (s *Service) Holds(ctx context.Context, workItemID, nodeID string) (bool, error) {
	var moved bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_nodes WHERE work_item_id = $1 AND generation > 1 AND node_id <> $2)`, workItemID, nodeID).Scan(&moved)
	return !moved, err
}

const part = 512 << 10 // NATS messages are limited to 1 MiB

// Serve answers one request of a node for an archive (node-daemon/checkpoint.mjs).
// It returns nil when another gateway may have the archive on its disk.
func (s *Service) Serve(ctx context.Context, nodeID string, body []byte) []byte {
	answer := func(v any) []byte { b, _ := json.Marshal(v); return b }
	var req struct {
		WorkItemID string `json:"work_item_id"`
		SHA256     string `json:"sha256"`
		Offset     int    `json:"offset"`
	}
	if json.Unmarshal(body, &req) != nil || req.Offset < 0 {
		return answer(map[string]string{"error": "invalid request"})
	}
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_checkpoints c JOIN work_item_nodes n USING (work_item_id)
		WHERE c.work_item_id = $1 AND c.sha256 = $2 AND c.state = 'stored' AND n.node_id = $3)`, req.WorkItemID, req.SHA256, nodeID).Scan(&ok); err != nil {
		log.Printf("handover: %v", err)
		return answer(map[string]string{"error": "the gateway cannot read its records"})
	}
	if !ok {
		return answer(map[string]string{"error": "this node has no such checkpoint"})
	}
	data, err := s.Archive(ctx, req.SHA256)
	if err != nil {
		log.Printf("handover: checkpoint %s of %s: %v", req.SHA256, req.WorkItemID, err)
		return nil
	}
	if req.Offset >= len(data) {
		return answer(map[string]string{"error": "there is no such part"})
	}
	return answer(map[string]any{"size": len(data), "data": data[req.Offset:min(req.Offset+part, len(data))]})
}

// Purge removes the checkpoints of items that ended long ago.
func (s *Service) Purge(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `DELETE FROM work_item_checkpoints c WHERE created_at < now() - $1::interval
		AND NOT EXISTS (SELECT 1 FROM work_items w WHERE w.id = c.work_item_id AND (w.terminal_at IS NULL OR w.terminal_at > now() - $1::interval))
		RETURNING sha256`, s.Keep)
	if err != nil {
		return err
	}
	shas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var errs []error
	for _, sha := range shas {
		var used bool
		if sha == "" {
			continue
		}
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_checkpoints WHERE sha256 = $1)`, sha).Scan(&used); err != nil || used {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, s.Blobs.Delete(ctx, sha))
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM run_stops WHERE finished_at < now() - $1::interval`, s.Keep)
	return errors.Join(append(errs, err)...)
}
