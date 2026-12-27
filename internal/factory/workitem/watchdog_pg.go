package workitem

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresWatchdogStore implements WatchdogStore backed by table
// `work_item_watchdogs` (migration 0045).
type PostgresWatchdogStore struct {
	pool *pgxpool.Pool
}

func NewPostgresWatchdogStore(pool *pgxpool.Pool) *PostgresWatchdogStore {
	if pool == nil {
		return nil
	}
	return &PostgresWatchdogStore{pool: pool}
}

func newWatchdogID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wdg_" + hex.EncodeToString(b[:])
}

func (s *PostgresWatchdogStore) GetWatchdog(ctx context.Context, workItemID string) (WatchdogConfig, error) {
	var cfg WatchdogConfig
	var instructions, lastFP, lastRun *string
	err := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, factory_id, work_item_id, watchdog_worker,
		       instructions, enabled, last_reviewed_fingerprint, last_review_run_id,
		       last_reviewed_at, created_by, created_at, updated_at, disabled_at
		FROM work_item_watchdogs
		WHERE work_item_id = $1
	`, workItemID).Scan(
		&cfg.ID, &cfg.WorkspaceID, &cfg.FactoryID, &cfg.WorkItemID, &cfg.WatchdogWorker,
		&instructions, &cfg.Enabled, &lastFP, &lastRun,
		&cfg.LastReviewedAt, &cfg.CreatedBy, &cfg.CreatedAt, &cfg.UpdatedAt, &cfg.DisabledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WatchdogConfig{}, ErrWatchdogNotFound
	}
	if err != nil {
		return WatchdogConfig{}, err
	}
	if instructions != nil {
		cfg.Instructions = *instructions
	}
	if lastFP != nil {
		cfg.LastReviewedFingerprint = *lastFP
	}
	if lastRun != nil {
		cfg.LastReviewRunID = *lastRun
	}
	return cfg, nil
}

func (s *PostgresWatchdogStore) UpsertWatchdog(ctx context.Context, cfg WatchdogConfig) (WatchdogConfig, error) {
	if strings.TrimSpace(cfg.ID) == "" {
		cfg.ID = newWatchdogID()
	}
	cfg.WatchdogWorker = strings.TrimSpace(cfg.WatchdogWorker)
	cfg.Instructions = strings.TrimSpace(cfg.Instructions)
	var instrPtr *string
	if cfg.Instructions != "" {
		instrPtr = &cfg.Instructions
	}
	now := time.Now().UTC()
	var out WatchdogConfig
	var instructions, lastFP, lastRun *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO work_item_watchdogs (
			id, workspace_id, factory_id, work_item_id, watchdog_worker,
			instructions, enabled, created_by, created_at, updated_at, disabled_at
		) VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7,$8,$8,NULL)
		ON CONFLICT (work_item_id) DO UPDATE SET
			watchdog_worker = EXCLUDED.watchdog_worker,
			instructions    = EXCLUDED.instructions,
			enabled         = TRUE,
			disabled_at     = NULL,
			updated_at      = EXCLUDED.updated_at
		RETURNING id, workspace_id, factory_id, work_item_id, watchdog_worker,
		          instructions, enabled, last_reviewed_fingerprint, last_review_run_id,
		          last_reviewed_at, created_by, created_at, updated_at, disabled_at
	`, cfg.ID, cfg.WorkspaceID, cfg.FactoryID, cfg.WorkItemID, cfg.WatchdogWorker,
		instrPtr, cfg.CreatedBy, now).Scan(
		&out.ID, &out.WorkspaceID, &out.FactoryID, &out.WorkItemID, &out.WatchdogWorker,
		&instructions, &out.Enabled, &lastFP, &lastRun,
		&out.LastReviewedAt, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt, &out.DisabledAt,
	)
	if err != nil {
		return WatchdogConfig{}, err
	}
	if instructions != nil {
		out.Instructions = *instructions
	}
	if lastFP != nil {
		out.LastReviewedFingerprint = *lastFP
	}
	if lastRun != nil {
		out.LastReviewRunID = *lastRun
	}
	return out, nil
}

func (s *PostgresWatchdogStore) DisableWatchdog(ctx context.Context, workItemID string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE work_item_watchdogs
		SET enabled = FALSE, disabled_at = $2, updated_at = $2
		WHERE work_item_id = $1
	`, workItemID, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrWatchdogNotFound
	}
	return nil
}

func (s *PostgresWatchdogStore) MarkWatchdogReviewed(ctx context.Context, workItemID, fingerprint, runID string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE work_item_watchdogs
		SET last_reviewed_fingerprint = $2,
		    last_review_run_id        = $3,
		    last_reviewed_at          = $4,
		    updated_at                = $4
		WHERE work_item_id = $1
	`, workItemID, fingerprint, runID, now)
	return err
}

func (s *PostgresWatchdogStore) ListActiveWatchdogs(ctx context.Context, limit int) ([]WatchdogConfig, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, factory_id, work_item_id, watchdog_worker,
		       instructions, enabled, last_reviewed_fingerprint, last_review_run_id,
		       last_reviewed_at, created_by, created_at, updated_at, disabled_at
		FROM work_item_watchdogs
		WHERE enabled = TRUE
		ORDER BY updated_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchdogConfig
	for rows.Next() {
		var cfg WatchdogConfig
		var instructions, lastFP, lastRun *string
		if err := rows.Scan(
			&cfg.ID, &cfg.WorkspaceID, &cfg.FactoryID, &cfg.WorkItemID, &cfg.WatchdogWorker,
			&instructions, &cfg.Enabled, &lastFP, &lastRun,
			&cfg.LastReviewedAt, &cfg.CreatedBy, &cfg.CreatedAt, &cfg.UpdatedAt, &cfg.DisabledAt,
		); err != nil {
			return nil, err
		}
		if instructions != nil {
			cfg.Instructions = *instructions
		}
		if lastFP != nil {
			cfg.LastReviewedFingerprint = *lastFP
		}
		if lastRun != nil {
			cfg.LastReviewRunID = *lastRun
		}
		out = append(out, cfg)
	}
	return out, rows.Err()
}
