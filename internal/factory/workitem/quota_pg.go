package workitem

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresQuota implements EngineQuota on engine_quota_reports.
type PostgresQuota struct{ Pool *pgxpool.Pool }

var _ EngineQuota = PostgresQuota{}

func (q PostgresQuota) runner(ctx context.Context) queryRunner {
	if tx, ok := TxFromContext(ctx); ok {
		return tx
	}
	return q.Pool
}

func (q PostgresQuota) Report(ctx context.Context, workItemID, engine string) (EngineReport, error) {
	r := EngineReport{WorkItemID: workItemID, Engine: engine}
	var secs int64
	err := q.runner(ctx).QueryRow(ctx, `SELECT workspace_id, out_until, reset_known, message, waits, waited_secs
		FROM engine_quota_reports WHERE work_item_id = $1 AND engine = $2`, workItemID, engine).
		Scan(&r.WorkspaceID, &r.Until, &r.ResetKnown, &r.Message, &r.Waits, &secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, nil
	}
	r.Waited = time.Duration(secs) * time.Second
	return r, err
}

func (q PostgresQuota) SaveReport(ctx context.Context, r EngineReport) error {
	_, err := q.runner(ctx).Exec(ctx, `
		INSERT INTO engine_quota_reports (work_item_id, engine, workspace_id, out_until, reset_known, message, waits, waited_secs)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (work_item_id, engine) DO UPDATE SET out_until = EXCLUDED.out_until, reset_known = EXCLUDED.reset_known,
			message = EXCLUDED.message, waits = EXCLUDED.waits, waited_secs = EXCLUDED.waited_secs, reported_at = NOW()`,
		r.WorkItemID, r.Engine, r.WorkspaceID, r.Until, r.ResetKnown, r.Message, r.Waits, int64(r.Waited.Seconds()))
	return err
}

func buildOutUntilQuery(workspaceID, workItemID, engine string, now time.Time) (string, []any) {
	// The second latest report is the time that two items agree on, so a false
	// one can neither put an engine out nor keep it out for longer.
	if engine != "" {
		return `SELECT GREATEST(
			(SELECT max(out_until) FROM engine_quota_reports WHERE work_item_id = $2 AND engine = $3 AND out_until > $4),
			(SELECT out_until FROM engine_quota_reports WHERE workspace_id = $1 AND engine = $3 AND out_until > $4
				ORDER BY out_until DESC OFFSET 1 LIMIT 1))`, []any{workspaceID, workItemID, engine, now}
	}
	return `SELECT GREATEST(
		(SELECT max(out_until) FROM engine_quota_reports WHERE work_item_id = $2 AND out_until > $3),
		(SELECT out_until FROM engine_quota_reports WHERE workspace_id = $1 AND engine = '' AND out_until > $3
			ORDER BY out_until DESC OFFSET 1 LIMIT 1))`, []any{workspaceID, workItemID, now}
}

func (q PostgresQuota) OutUntil(ctx context.Context, workspaceID, workItemID, engine string, now time.Time) (time.Time, error) {
	var until *time.Time
	query, args := buildOutUntilQuery(workspaceID, workItemID, engine, now)
	err := q.runner(ctx).QueryRow(ctx, query, args...).Scan(&until)
	if err != nil || until == nil {
		return time.Time{}, err
	}
	return *until, nil
}

// EngineOutage is an engine that is out, as the console shows it.
type EngineOutage struct {
	Engine string `json:"engine"`
	// Confirmed says that the whole workspace waits, not only the one item that
	// reported it.
	Confirmed  bool      `json:"confirmed"`
	Until      time.Time `json:"until"`
	ResetKnown bool      `json:"reset_known"`
	Message    string    `json:"message"`
	// Waiting counts the items that wait for the engine.
	Waiting int `json:"waiting"`
}

// Outages lists the engines that are out in a workspace.
func (q PostgresQuota) Outages(ctx context.Context, workspaceID string) ([]EngineOutage, error) {
	rows, err := q.Pool.Query(ctx, `
		WITH ranked AS (
			SELECT engine, out_until, reset_known, message,
				row_number() OVER w AS place, count(*) OVER (PARTITION BY engine) AS reports
			FROM engine_quota_reports WHERE workspace_id = $1 AND out_until > NOW()
			WINDOW w AS (PARTITION BY engine ORDER BY out_until DESC))
		SELECT engine, reports > 1, out_until, reset_known, message,
			(SELECT count(*) FROM work_items w WHERE w.workspace_id = $1 AND w.state IN ('queued', 'running')
				AND w.result->'pending'->>'engine' = ranked.engine)
		FROM ranked WHERE place = LEAST(reports, 2) ORDER BY engine`, workspaceID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EngineOutage, error) {
		var o EngineOutage
		return o, row.Scan(&o.Engine, &o.Confirmed, &o.Until, &o.ResetKnown, &o.Message, &o.Waiting)
	})
	if out == nil {
		out = []EngineOutage{}
	}
	return out, err
}

// HasUnknownReset reports whether the workspace currently has an active outage
// for engine whose reset timestamp was not supplied by the provider.
func (q PostgresQuota) HasUnknownReset(ctx context.Context, workspaceID, engine string, now time.Time) (bool, error) {
	var unknown bool
	err := q.runner(ctx).QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM engine_quota_reports
		WHERE workspace_id = $1 AND engine = $2 AND out_until > $3 AND NOT reset_known
	)`, workspaceID, engine, now).Scan(&unknown)
	return unknown, err
}

// Clear forgets that an engine is out. The next tick starts what waited for it.
// It reports false when nothing was known.
func (q PostgresQuota) Clear(ctx context.Context, workspaceID, engine string) (bool, error) {
	cleared := false
	err := pgx.BeginFunc(ctx, q.Pool, func(tx pgx.Tx) error {
		// Items first, as a work item does: it locks itself, then its report.
		if _, err := tx.Exec(ctx, `UPDATE work_items SET result = result #- '{pending,next_look}'
			WHERE workspace_id = $1 AND state IN ('queued', 'running') AND result->'pending'->>'engine' = $2`, workspaceID, engine); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM engine_quota_reports WHERE workspace_id = $1 AND engine = $2`, workspaceID, engine)
		cleared = err == nil && tag.RowsAffected() > 0
		return err
	})
	return cleared, err
}
