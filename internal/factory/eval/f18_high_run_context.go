package eval

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresRunContextResolver binds a run_id to its owning factory/workspace and
// terminal run state from F16 storage (stage_runs + work_items), so manual
// rescore never trusts caller-supplied state or output (F18-F3).
type PostgresRunContextResolver struct {
	pool *pgxpool.Pool
}

func NewPostgresRunContextResolver(pool *pgxpool.Pool) *PostgresRunContextResolver {
	return &PostgresRunContextResolver{pool: pool}
}

var _ RunContextResolver = (*PostgresRunContextResolver)(nil)

func (r *PostgresRunContextResolver) ResolveRun(ctx context.Context, runID string) (RunContext, error) {
	if r == nil || r.pool == nil || runID == "" {
		return RunContext{}, ErrNotFound
	}
	const q = `SELECT sr.id, sr.run_id, wi.workspace_id, wi.factory_id, sr.work_item_id,
		sr.stage, sr.worker, sr.state, COALESCE(sr.output_text, ''), sr.output_json,
		sr.kind, wi.definition_snapshot_id, wi.state, wi.source
		FROM stage_runs sr
		JOIN work_items wi ON wi.id = sr.work_item_id
		WHERE sr.run_id = $1`
	var (
		rc     RunContext
		outRaw []byte
	)
	err := r.pool.QueryRow(ctx, q, runID).Scan(
		&rc.StageRunID, &rc.RunID, &rc.WorkspaceID, &rc.FactoryID,
		&rc.WorkItemID, &rc.Stage, &rc.WorkerSlug, &rc.State,
		&rc.OutputText, &outRaw,
		&rc.Kind, &rc.DefinitionSnapshotID, &rc.WorkItemState, &rc.Source,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunContext{}, ErrNotFound
	}
	if err != nil {
		return RunContext{}, err
	}
	if len(outRaw) > 0 {
		_ = json.Unmarshal(outRaw, &rc.OutputJSON)
	}
	return rc, nil
}

// Transcript implements TranscriptSource, so a judge that runs after a restart
// still has the run's output.
func (r *PostgresRunContextResolver) Transcript(ctx context.Context, runID string) (string, map[string]any, error) {
	rc, err := r.ResolveRun(ctx, runID)
	if err != nil {
		return "", nil, err
	}
	return rc.OutputText, rc.OutputJSON, nil
}
