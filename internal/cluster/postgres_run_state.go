package cluster

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// maxCachedRunStates bounds PostgresRunStore.last so a long-lived gateway
	// cannot leak unbounded memory across completed runs.
	maxCachedRunStates = 10_000

	runStoreMaxOpenConns    = 25
	runStoreMaxIdleConns    = 10
	runStoreConnMaxLifetime = 30 * time.Minute
	runStoreConnMaxIdleTime = 5 * time.Minute

	defaultRunListAllLimit = 2000
	maxRunListAllLimit     = 10000
)

func runListAllLimit() int {
	raw := strings.TrimSpace(os.Getenv("AEGIS_RUN_LIST_MAX"))
	if raw == "" {
		return defaultRunListAllLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultRunListAllLimit
	}
	if n > maxRunListAllLimit {
		return maxRunListAllLimit
	}
	return n
}

// PostgresRunStore is the durable RunStore.
//
// The in-process map it replaces meant a gateway restart lost the task tree
// while every budget ceiling survived - so the same operator view showed money
// being spent against run lists that no longer existed.
//
// Schema: db/migrations/0014_run_state.sql.
type PostgresRunStore struct {
	db     *sql.DB
	ownsDB bool

	// last caches the record we believe is in the database, so a write is
	// issued only when the resolved record actually changes. The consumer sees
	// one event per line of agent output, and without this a chatty run would
	// issue an UPDATE per line.
	mu   sync.Mutex
	last map[string]lastWritten
}

type lastWritten struct {
	status, task, workspace string
	lane                    string
	engine, model, nodeID   string
	costUSD                 float64
	durationMS              int64
	createdAt               time.Time
	cachedAt                time.Time
	writtenAt               time.Time // by this process
}

// runSeenEvery is how often an event that changes nothing still moves
// updated_at. Every gateway can then see that the run is alive.
const runSeenEvery = 15 * time.Second

// NewPostgresRunStoreWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresRunStoreWithDB(db *sql.DB) *PostgresRunStore {
	return &PostgresRunStore{db: db, ownsDB: false, last: map[string]lastWritten{}}
}

// NewPostgresRunStore opens the pool and verifies it can reach the database, so
// a misconfigured DSN fails at startup rather than at the first run event.
func NewPostgresRunStore(ctx context.Context, dsn string) (*PostgresRunStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: open: %w", err)
	}
	db.SetMaxOpenConns(runStoreMaxOpenConns)
	db.SetMaxIdleConns(runStoreMaxIdleConns)
	db.SetConnMaxLifetime(runStoreConnMaxLifetime)
	db.SetConnMaxIdleTime(runStoreConnMaxIdleTime)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("cluster/pg: ping: %w", err)
	}
	return &PostgresRunStore{db: db, ownsDB: true, last: map[string]lastWritten{}}, nil
}

// recordLastLocked updates the bounded in-memory cache for runID. Caller holds s.mu.
func (s *PostgresRunStore) recordLastLocked(rec RunRecord) {
	if s.last == nil {
		s.last = map[string]lastWritten{}
	}
	if _, exists := s.last[rec.RunID]; !exists && len(s.last) >= maxCachedRunStates {
		for id, v := range s.last {
			if Terminal(v.status) {
				delete(s.last, id)
				if len(s.last) < maxCachedRunStates {
					break
				}
			}
		}
		if len(s.last) >= maxCachedRunStates {
			var oldestID string
			var oldestAt time.Time
			for id, v := range s.last {
				if oldestID == "" || v.cachedAt.Before(oldestAt) {
					oldestID, oldestAt = id, v.cachedAt
				}
			}
			delete(s.last, oldestID)
		}
	}
	prev := s.last[rec.RunID]
	s.last[rec.RunID] = lastWritten{
		status: rec.Status, task: rec.TaskID, workspace: rec.WorkspaceID, lane: rec.Lane,
		engine: rec.Engine, model: rec.Model, nodeID: rec.NodeID,
		costUSD: rec.CostUSD, durationMS: rec.DurationMS, createdAt: rec.CreatedAt, cachedAt: time.Now(),
		writtenAt: prev.writtenAt,
	}
}

// Close releases the pool.
func (s *PostgresRunStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Set updates only the status, preserving attribution the row already carries.
func (s *PostgresRunStore) Set(runID, status string) {
	s.SetRecord(RunRecord{RunID: runID, Status: status})
}

// SetRecord writes a run record.
//
// Fields left empty keep what the row has, so a status-only event does not erase
// attribution. The write is skipped when nothing changed (see runSeenEvery).
//
// A failed write is NOT cached, so the next event for that run retries it. The
// methods return no error because their callers are a NATS delivery callback
// and two handlers that have already committed to a response; a failure is
// logged loudly and the next event repairs the record.
func (s *PostgresRunStore) SetRecord(rec RunRecord) {
	if rec.RunID == "" {
		return
	}
	given := rec
	s.mu.Lock()
	prev := s.last[rec.RunID]
	if rec.TaskID == "" {
		rec.TaskID = prev.task
	}
	if rec.WorkspaceID == "" {
		rec.WorkspaceID = prev.workspace
	}
	if rec.Status == "" {
		rec.Status = prev.status
	}
	if rec.Engine == "" {
		rec.Engine = prev.engine
	}
	if rec.Model == "" {
		rec.Model = prev.model
	}
	if rec.NodeID == "" {
		rec.NodeID = prev.nodeID
	}
	if rec.CostUSD <= prev.costUSD {
		rec.CostUSD = prev.costUSD
	}
	if rec.DurationMS <= 0 {
		rec.DurationMS = prev.durationMS
	}
	rec.Status = nextStatus(prev.status, rec.Status)
	if (final(rec.Status) || time.Since(prev.writtenAt) < runSeenEvery) &&
		prev.status == rec.Status && prev.task == rec.TaskID && prev.workspace == rec.WorkspaceID &&
		prev.engine == rec.Engine && prev.model == rec.Model && prev.nodeID == rec.NodeID &&
		prev.costUSD == rec.CostUSD && prev.durationMS == rec.DurationMS {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	// Only what the caller gave: another gateway may have written the rest since.
	stored, err := s.upsert(context.Background(), given)
	if errors.Is(err, sql.ErrNoRows) {
		return // no status has ever been supplied for this run
	}
	if err != nil {
		log.Printf("cluster: run_state upsert %s failed (will retry on the next event): %v", rec.RunID, err)
		return
	}
	s.mu.Lock()
	s.recordLastLocked(stored)
	last := s.last[rec.RunID]
	last.writtenAt = time.Now()
	s.last[rec.RunID] = last
	s.mu.Unlock()
}

// upsert returns the row as it is afterwards. Other gateways write it too, so
// the row and not the cache decides which status a run can take.
func (s *PostgresRunStore) upsert(ctx context.Context, rec RunRecord) (RunRecord, error) {
	if rec.Status == "" {
		stored, err := scanRun(s.db.QueryRowContext(ctx, `
			UPDATE run_state SET
			       task_id = COALESCE(NULLIF($2, ''), task_id), workspace_id = COALESCE(NULLIF($3, ''), workspace_id),
			       engine = COALESCE(NULLIF($4, ''), engine), model = COALESCE(NULLIF($5, ''), model),
			       node_id = COALESCE(NULLIF($6, ''), node_id), cost_usd = GREATEST(cost_usd, NULLIF($7::double precision, 0)),
			       duration_ms = COALESCE(NULLIF($8::bigint, 0), duration_ms), updated_at = now()
			 WHERE run_id = $1 RETURNING `+runColumns,
			rec.RunID, rec.TaskID, rec.WorkspaceID, rec.Engine, rec.Model, rec.NodeID, rec.CostUSD, rec.DurationMS))
		if err != nil {
			return stored, fmt.Errorf("update %s: %w", rec.RunID, err)
		}
		return stored, nil
	}
	var createdAt any
	if !rec.CreatedAt.IsZero() {
		createdAt = rec.CreatedAt
	}
	stored, err := scanRun(s.db.QueryRowContext(ctx, `
		INSERT INTO run_state (
			run_id, task_id, workspace_id, status, lane, prompt_preview, created_at, started_by,
			engine, model, node_id, cost_usd, duration_ms, parent_run_id
		)
		VALUES (
			$1, NULLIF($2, ''), NULLIF($3, ''), $4, NULLIF($5, ''), NULLIF($6, ''), COALESCE($7, now()), NULLIF($8, ''),
			NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, ''), NULLIF($12::double precision, 0), NULLIF($13::bigint, 0), NULLIF($14, '')
		)
		ON CONFLICT (run_id) DO UPDATE
		   -- as nextStatus: a late event must not reopen a run
		   SET status = CASE WHEN run_state.status IN ('COMPLETED', 'FAILED', 'CANCELLED')
		                       OR (run_state.status = 'RUNNING' AND EXCLUDED.status = 'QUEUED')
		                     THEN run_state.status ELSE EXCLUDED.status END,
		       task_id = COALESCE(EXCLUDED.task_id, run_state.task_id),
		       workspace_id = COALESCE(EXCLUDED.workspace_id, run_state.workspace_id),
		       lane = COALESCE(EXCLUDED.lane, run_state.lane),
		       prompt_preview = COALESCE(EXCLUDED.prompt_preview, run_state.prompt_preview),
		       created_at = COALESCE(run_state.created_at, EXCLUDED.created_at, now()),
		       started_by = COALESCE(run_state.started_by, EXCLUDED.started_by),
		       engine = COALESCE(EXCLUDED.engine, run_state.engine),
		       model = COALESCE(EXCLUDED.model, run_state.model),
		       node_id = COALESCE(EXCLUDED.node_id, run_state.node_id),
		       cost_usd = GREATEST(run_state.cost_usd, EXCLUDED.cost_usd),
		       duration_ms = COALESCE(EXCLUDED.duration_ms, run_state.duration_ms),
		       parent_run_id = COALESCE(run_state.parent_run_id, EXCLUDED.parent_run_id),
		       updated_at = now()
		RETURNING `+runColumns,
		rec.RunID, rec.TaskID, rec.WorkspaceID, rec.Status, rec.Lane, rec.PromptPreview, createdAt, rec.StartedBy,
		rec.Engine, rec.Model, rec.NodeID, rec.CostUSD, rec.DurationMS, rec.ParentRunID))
	if err != nil {
		return stored, fmt.Errorf("upsert %s: %w", rec.RunID, err)
	}
	return stored, nil
}

const runColumns = `run_id, COALESCE(task_id, ''), COALESCE(workspace_id, ''), status,
		       COALESCE(lane, ''), COALESCE(prompt_preview, ''), COALESCE(started_by, ''),
		       COALESCE(engine, ''), COALESCE(model, ''), COALESCE(node_id, ''),
		       COALESCE(cost_usd, 0), COALESCE(duration_ms, 0),
		       COALESCE(parent_run_id, ''), created_at, updated_at`

// scanRun reads one row of runColumns.
func scanRun(row interface{ Scan(...any) error }) (RunRecord, error) {
	var rec RunRecord
	err := row.Scan(
		&rec.RunID, &rec.TaskID, &rec.WorkspaceID, &rec.Status,
		&rec.Lane, &rec.PromptPreview, &rec.StartedBy,
		&rec.Engine, &rec.Model, &rec.NodeID,
		&rec.CostUSD, &rec.DurationMS, &rec.ParentRunID, &rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

// Get returns the run status, or false when the run is unknown.
func (s *PostgresRunStore) Get(runID string) (string, bool) {
	rec, ok := s.Record(runID)
	return rec.Status, ok
}

// Record returns a run.
func (s *PostgresRunStore) Record(runID string) (RunRecord, bool) {
	if runID == "" {
		return RunRecord{}, false
	}
	rec, err := scanRun(s.db.QueryRowContext(context.Background(), `
		SELECT `+runColumns+`
		  FROM run_state WHERE run_id = $1`, runID))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("cluster: run_state read %s failed: %v", runID, err)
		}
		return RunRecord{}, false
	}
	s.mu.Lock()
	s.recordLastLocked(rec)
	s.mu.Unlock()
	return rec, true
}

// CachedRecord returns a recently cached RunRecord when populated within maxAge,
// avoiding a synchronous Postgres SELECT on every streaming stdout event while
// picking up cross-gateway cancels within maxAge.
func (s *PostgresRunStore) CachedRecord(runID string, maxAge time.Duration) (RunRecord, bool) {
	if runID == "" {
		return RunRecord{}, false
	}
	if maxAge > 0 {
		s.mu.Lock()
		v, ok := s.last[runID]
		s.mu.Unlock()
		if ok && !v.cachedAt.IsZero() && time.Since(v.cachedAt) < maxAge {
			return RunRecord{
				RunID: runID, TaskID: v.task, WorkspaceID: v.workspace, Status: v.status,
				Lane: v.lane, Engine: v.engine, Model: v.model, NodeID: v.nodeID,
				CostUSD: v.costUSD, DurationMS: v.durationMS, CreatedAt: v.createdAt,
			}, true
		}
	}
	return s.Record(runID)
}

// ListByTask returns every run attributed to a task, oldest first.
//
// This is the one read that returns an error. GET /api/v1/tasks/:id renders an
// empty tree as "this task has done nothing", which is exactly the wrong thing
// to say when the database is unreachable - the caller must be able to tell a
// genuinely idle task from an unreadable one.
func (s *PostgresRunStore) ListByTask(taskID string) ([]RunRecord, error) {
	if taskID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(context.Background(), `
		SELECT `+runColumns+`
		  FROM run_state WHERE task_id = $1
		 ORDER BY updated_at ASC, run_id ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: list %s: %w", taskID, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RunRecord, 0, 8)
	for rows.Next() {
		rec, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("cluster/pg: scan: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster/pg: rows: %w", err)
	}
	return out, nil
}

// ListAll returns up to runListAllLimit() most-recently-updated runs, newest
// first. Bounded on purpose so 10-second Admin Console polls (/api/v1/attention,
// /api/v1/runs) use the 0059 composite index and never transfer unbounded
// historical run_state tables into gateway RAM.
func (s *PostgresRunStore) ListAll() ([]RunRecord, error) {
	return s.ListRecent(runListAllLimit())
}

// ListRecent returns at most limit runs ordered by updated_at DESC, run_id ASC.
func (s *PostgresRunStore) ListRecent(limit int) ([]RunRecord, error) {
	if limit <= 0 {
		limit = defaultRunListAllLimit
	}
	if limit > maxRunListAllLimit {
		limit = maxRunListAllLimit
	}
	rows, err := s.db.QueryContext(context.Background(), `
		SELECT `+runColumns+`
		  FROM run_state
		 ORDER BY updated_at DESC, run_id ASC
		 LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: list all: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RunRecord, 0, 16)
	for rows.Next() {
		rec, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("cluster/pg: scan: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster/pg: rows: %w", err)
	}
	return out, nil
}
