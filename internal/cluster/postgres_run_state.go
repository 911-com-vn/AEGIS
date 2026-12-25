package cluster

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresRunStore is the durable RunStore.
//
// The in-process map it replaces meant a gateway restart lost the task tree
// while every budget ceiling survived - so the same operator view showed money
// being spent against run lists that no longer existed.
//
// Schema: db/migrations/0014_run_state.sql.
type PostgresRunStore struct {
	db *sql.DB

	// last caches the record we believe is in the database, so a write is
	// issued only when the resolved record actually changes. The consumer sees
	// one event per line of agent output, and without this a chatty run would
	// issue an UPDATE per line.
	mu   sync.Mutex
	last map[string]lastWritten
}

type lastWritten struct{ status, task, workspace string }

// NewPostgresRunStore opens the pool and verifies it can reach the database, so
// a misconfigured DSN fails at startup rather than at the first run event.
func NewPostgresRunStore(ctx context.Context, dsn string) (*PostgresRunStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: open: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("cluster/pg: ping: %w", err)
	}
	return &PostgresRunStore{db: db, last: map[string]lastWritten{}}, nil
}

// Close releases the pool.
func (s *PostgresRunStore) Close() error { return s.db.Close() }

// Set updates only the status, preserving attribution the row already carries.
func (s *PostgresRunStore) Set(runID, status string) {
	s.SetRecord(RunRecord{RunID: runID, Status: status})
}

// SetRecord writes a run record.
//
// Fields left empty are resolved from what was last written, which matches the
// in-memory store and stops a status-only event from erasing attribution. The
// write is skipped entirely when nothing changed.
//
// A failed write is NOT cached, so the next event for that run retries it. The
// methods return no error because their callers are a NATS delivery callback
// and two handlers that have already committed to a response; a failure is
// logged loudly and the next event repairs the record.
func (s *PostgresRunStore) SetRecord(rec RunRecord) {
	if rec.RunID == "" {
		return
	}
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
	if rec.Status == "" {
		// Nothing to record: no status has ever been supplied for this run.
		s.mu.Unlock()
		return
	}
	if prev.status == rec.Status && prev.task == rec.TaskID && prev.workspace == rec.WorkspaceID {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if err := s.upsert(context.Background(), rec); err != nil {
		log.Printf("cluster: run_state upsert %s failed (will retry on the next event): %v", rec.RunID, err)
		return
	}
	s.mu.Lock()
	s.last[rec.RunID] = lastWritten{status: rec.Status, task: rec.TaskID, workspace: rec.WorkspaceID}
	s.mu.Unlock()
}

func (s *PostgresRunStore) upsert(ctx context.Context, rec RunRecord) error {
	var createdAt any
	if !rec.CreatedAt.IsZero() {
		createdAt = rec.CreatedAt
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO run_state (run_id, task_id, workspace_id, status, lane, prompt_preview, created_at)
		VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), $4, NULLIF($5, ''), NULLIF($6, ''), COALESCE($7, now()))
		ON CONFLICT (run_id) DO UPDATE
		   -- cancelled is final: late events from a stopping agent must not reopen it
		   SET status = CASE WHEN run_state.status = 'CANCELLED' THEN run_state.status ELSE EXCLUDED.status END,
		       task_id = COALESCE(EXCLUDED.task_id, run_state.task_id),
		       workspace_id = COALESCE(EXCLUDED.workspace_id, run_state.workspace_id),
		       lane = COALESCE(EXCLUDED.lane, run_state.lane),
		       prompt_preview = COALESCE(EXCLUDED.prompt_preview, run_state.prompt_preview),
		       created_at = COALESCE(run_state.created_at, EXCLUDED.created_at, now()),
		       updated_at = now()`,
		rec.RunID, rec.TaskID, rec.WorkspaceID, rec.Status, rec.Lane, rec.PromptPreview, createdAt)
	if err != nil {
		return fmt.Errorf("upsert %s: %w", rec.RunID, err)
	}
	return nil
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
	var (
		rec  RunRecord
		task sql.NullString
		ws   sql.NullString
			lane   sql.NullString
			preview   sql.NullString
	)
	err := s.db.QueryRowContext(context.Background(), `
		SELECT run_id, task_id, workspace_id, status, lane, prompt_preview, created_at, updated_at
		  FROM run_state WHERE run_id = $1`, runID).
		Scan(&rec.RunID, &task, &ws, &rec.Status, &lane, &preview, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("cluster: run_state read %s failed: %v", runID, err)
		}
		return RunRecord{}, false
	}
	rec.TaskID = task.String
	rec.WorkspaceID = ws.String
			rec.Lane = lane.String
			rec.PromptPreview = preview.String
	return rec, true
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
		SELECT run_id, task_id, workspace_id, status, lane, prompt_preview, created_at, updated_at
		  FROM run_state WHERE task_id = $1
		 ORDER BY updated_at ASC, run_id ASC`, taskID)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: list %s: %w", taskID, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RunRecord, 0, 8)
	for rows.Next() {
		var (
			rec  RunRecord
			task sql.NullString
			ws   sql.NullString
			lane   sql.NullString
			preview   sql.NullString
		)
		if err := rows.Scan(&rec.RunID, &task, &ws, &rec.Status, &lane, &preview, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("cluster/pg: scan: %w", err)
		}
		rec.TaskID = task.String
		rec.WorkspaceID = ws.String
			rec.Lane = lane.String
			rec.PromptPreview = preview.String
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster/pg: rows: %w", err)
	}
	return out, nil
}

// ListAll returns every run the store knows about, newest first. Used by the
// gateway admin endpoint GET /api/v1/runs so the admin console can render the
// full list without a workspace/task key. Errors are returned (not swallowed)
// for the same reason ListByTask returns them: a render that silently shows
// "no runs" on an unreadable database would hide an outage.
func (s *PostgresRunStore) ListAll() ([]RunRecord, error) {
	rows, err := s.db.QueryContext(context.Background(), `
		SELECT run_id, task_id, workspace_id, status, lane, prompt_preview, created_at, updated_at
		  FROM run_state
		 ORDER BY updated_at DESC, run_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("cluster/pg: list all: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RunRecord, 0, 16)
	for rows.Next() {
		var (
			rec  RunRecord
			task sql.NullString
			ws   sql.NullString
			lane   sql.NullString
			preview   sql.NullString
		)
		if err := rows.Scan(&rec.RunID, &task, &ws, &rec.Status, &lane, &preview, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("cluster/pg: scan: %w", err)
		}
		rec.TaskID = task.String
		rec.WorkspaceID = ws.String
			rec.Lane = lane.String
			rec.PromptPreview = preview.String
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("cluster/pg: rows: %w", err)
	}
	return out, nil
}
