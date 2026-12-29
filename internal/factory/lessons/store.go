package lessons

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// PostgresStore keeps lessons in factory_lessons.
type PostgresStore struct {
	Pool *pgxpool.Pool
	// OnDecided, when set, hears of each change of state or wording, with the
	// lesson as it is now and its state before. It runs in the same transaction.
	OnDecided func(ctx context.Context, l Lesson, before string)
}

type runner interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s *PostgresStore) db(ctx context.Context) runner {
	if tx, ok := workitem.TxFromContext(ctx); ok {
		return tx
	}
	return s.Pool
}

// Add implements Store.
func (s *PostgresStore) Add(ctx context.Context, l Lesson, dedupeKey string) error {
	if l.Files == nil {
		l.Files = []string{}
	}
	files, err := json.Marshal(l.Files)
	if err != nil {
		return err
	}
	_, err = s.db(ctx).Exec(ctx, `
		INSERT INTO factory_lessons (id, workspace_id, factory_id, state, kind, lesson, work_item_id, evidence_url, evidence, files, dedupe_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (factory_id, dedupe_key) DO NOTHING`,
		l.ID, l.WorkspaceID, l.FactoryID, l.State, l.Kind, l.Text, l.WorkItemID, l.EvidenceURL, l.Evidence, files, dedupeKey)
	return err
}

const selectLessons = `
	SELECT l.id, l.workspace_id, l.factory_id, l.state, l.kind, l.lesson, l.work_item_id, l.evidence_url, l.evidence, l.files,
		l.decided_by, l.decided_at, l.created_at, l.retire_proposed, l.merged_into,
		COALESCE(u.uses, 0), COALESCE(u.passed, 0), COALESCE(u.held, 0), COALESCE(u.held_passed, 0), COALESCE(u.merged, 0)
	FROM factory_lessons l LEFT JOIN LATERAL (
		SELECT count(*) FILTER (WHERE NOT x.held_out AND sr.output_json ? '_verify') AS uses,
			count(*) FILTER (WHERE NOT x.held_out AND (sr.output_json->'_verify'->>'passed')::boolean) AS passed,
			count(*) FILTER (WHERE x.held_out AND sr.output_json ? '_verify') AS held,
			count(*) FILTER (WHERE x.held_out AND (sr.output_json->'_verify'->>'passed')::boolean) AS held_passed,
			count(DISTINCT p.work_item_id) FILTER (WHERE NOT x.held_out AND p.state = 'merged' AND p.aftermath NOT IN ('reverted', 'broke_main')) AS merged
		FROM factory_lesson_uses x JOIN stage_runs sr ON sr.id = x.stage_run_id
			LEFT JOIN factory_publications p ON p.work_item_id = x.work_item_id
		WHERE x.lesson_id = l.id) u ON TRUE
	WHERE l.factory_id = $1`

func (s *PostgresStore) list(ctx context.Context, where string, args ...any) ([]Lesson, error) {
	rows, err := s.db(ctx).Query(ctx, selectLessons+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lesson{}
	for rows.Next() {
		var l Lesson
		var files []byte
		if err := rows.Scan(&l.ID, &l.WorkspaceID, &l.FactoryID, &l.State, &l.Kind, &l.Text, &l.WorkItemID, &l.EvidenceURL, &l.Evidence, &files,
			&l.DecidedBy, &l.DecidedAt, &l.CreatedAt, &l.RetireProposed, &l.MergedInto,
			&l.Stats.Uses, &l.Stats.Passed, &l.Stats.HeldOut, &l.Stats.HeldOutPassed, &l.Stats.MergedItems); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(files, &l.Files); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Active implements Store.
func (s *PostgresStore) Active(ctx context.Context, factoryID string) ([]Lesson, error) {
	return s.list(ctx, ` AND l.state = 'active' ORDER BY l.created_at DESC LIMIT 200`, factoryID)
}

// List returns the lessons of a factory, those that wait for a person first.
func (s *PostgresStore) List(ctx context.Context, factoryID string) ([]Lesson, error) {
	return s.list(ctx, ` ORDER BY array_position(ARRAY['candidate','active','retired'], l.state), l.created_at DESC LIMIT 200`, factoryID)
}

// RecordUses implements Store.
func (s *PostgresStore) RecordUses(ctx context.Context, lessonIDs []string, stageRunID, workItemID string, heldOut bool) error {
	_, err := s.db(ctx).Exec(ctx, `
		INSERT INTO factory_lesson_uses (lesson_id, stage_run_id, work_item_id, held_out)
		SELECT id, $2, $3, $4 FROM unnest($1::text[]) AS id ON CONFLICT DO NOTHING`, lessonIDs, stageRunID, workItemID, heldOut)
	return err
}

// Decide activates or retires a lesson. The person may reword it.
func (s *PostgresStore) Decide(ctx context.Context, factoryID, id, state, text, by string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var before, was string
		err := tx.QueryRow(ctx, `SELECT state, lesson FROM factory_lessons WHERE factory_id = $1 AND id = $2 FOR UPDATE`, factoryID, id).Scan(&before, &was)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE factory_lessons SET state = $3, lesson = COALESCE(NULLIF($4, ''), lesson), decided_by = $5, decided_at = NOW(),
				retire_proposed = '', merged_into = ''
			WHERE factory_id = $1 AND id = $2`, factoryID, id, state, text, by); err != nil {
			return err
		}
		if s.OnDecided == nil || (before == state && (text == "" || text == was)) {
			return nil
		}
		ctx := workitem.WithTx(ctx, tx)
		all, err := s.list(ctx, ` AND l.id = $2`, factoryID, id)
		if err != nil {
			return err
		}
		s.OnDecided(ctx, all[0], before)
		return nil
	})
}
