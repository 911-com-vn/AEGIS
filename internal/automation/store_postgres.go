package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresAutomationStore persists automations in migration 0015's table.
// Schedules survive restarts - the in-memory store stays the dev/test path.
type PostgresAutomationStore struct {
	// A pool, not one connection: the HTTP API, the scheduler and the outbox
	// dispatcher use the store at the same time.
	db       *pgxpool.Pool
	ownsPool bool
}

// NewPostgresAutomationStoreWithPool wraps an externally managed shared pool.
func NewPostgresAutomationStoreWithPool(pool *pgxpool.Pool) *PostgresAutomationStore {
	return &PostgresAutomationStore{db: pool, ownsPool: false}
}

func NewPostgresAutomationStore(ctx context.Context, dsn string) (*PostgresAutomationStore, error) {
	db, err := pgpoolcfg.NewPool(ctx, dsn, pgpoolcfg.DefaultStoreMaxConns, "AEGIS_PG_STORE_MAX_CONNS")
	if err != nil {
		return nil, fmt.Errorf("automation/pg: connect: %w", err)
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("automation/pg: ping: %w", err)
	}
	return &PostgresAutomationStore{db: db, ownsPool: true}, nil
}

func (s *PostgresAutomationStore) Close(context.Context) error {
	if s.ownsPool && s.db != nil {
		s.db.Close()
	}
	return nil
}

// scanAutomation mirrors the row order of automationColumns.
func scanAutomation(row interface{ Scan(dest ...any) error }) (Automation, error) {
	var a Automation
	var tmpl, spec []byte
	var kind string
	var intervalSeconds sql.NullInt64
	var lastRunID, lastOccurrence sql.NullString
	var lastFiredAt, createdAt sql.NullTime
	var consecutiveFailures sql.NullInt64
	var autoPausedReason sql.NullString
	var autoPausedAt sql.NullTime
	var maxFiresPerHour sql.NullInt64
	if err := row.Scan(
		&a.ID,
		&a.WorkspaceID,
		&a.Enabled,
		&kind,
		&intervalSeconds,
		&tmpl,
		&lastRunID,
		&lastOccurrence,
		&lastFiredAt,
		&createdAt,
		&spec,
		&consecutiveFailures,
		&autoPausedReason,
		&autoPausedAt,
		&maxFiresPerHour,
	); err != nil {
		return a, err
	}
	if consecutiveFailures.Valid {
		a.ConsecutiveFailures = int(consecutiveFailures.Int64)
	}
	if autoPausedReason.Valid {
		a.AutoPausedReason = autoPausedReason.String
	}
	if autoPausedAt.Valid {
		a.AutoPausedAt = autoPausedAt.Time
	}
	if maxFiresPerHour.Valid {
		a.MaxFiresPerHour = int(maxFiresPerHour.Int64)
	}
	if intervalSeconds.Valid {
		a.Trigger.IntervalSeconds = int(intervalSeconds.Int64)
	}
	if lastRunID.Valid {
		a.LastRunID = lastRunID.String
	}
	if lastOccurrence.Valid {
		a.LastOccurrence = lastOccurrence.String
	}
	if lastFiredAt.Valid {
		a.LastFiredAt = lastFiredAt.Time
	}
	if createdAt.Valid {
		a.CreatedAt = createdAt.Time
	}
	if len(tmpl) > 0 {
		if err := json.Unmarshal(tmpl, &a.Template); err != nil {
			return a, fmt.Errorf("automation/pg: unmarshal template: %w", err)
		}
	}
	switch kind {
	case "webhook":
		a.Trigger.Kind = TriggerWebhook
	case "event":
		a.Trigger.Kind = TriggerEvent
	case "cron", "schedule":
		a.Trigger.Kind = TriggerCron
	case "db_change":
		a.Trigger.Kind = TriggerDBChange
		var t Trigger
		if err := json.Unmarshal(spec, &t); err != nil {
			return a, fmt.Errorf("automation/pg: unmarshal trigger: %w", err)
		}
		a.Trigger.TableSlug, a.Trigger.Ops = t.TableSlug, t.Ops
	default:
		a.Trigger.Kind = TriggerInterval
	}
	return a, nil
}

func (s *PostgresAutomationStore) Create(ctx context.Context, a Automation) error {
	tmpl, err := json.Marshal(a.Template)
	if err != nil {
		return fmt.Errorf("automation/pg: marshal template: %w", err)
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	spec := []byte("{}")
	if a.Trigger.Kind == TriggerDBChange {
		if spec, err = json.Marshal(a.Trigger); err != nil {
			return fmt.Errorf("automation/pg: marshal trigger: %w", err)
		}
	}
	// created_by is NOT NULL; the template's principal is who asked for it.
	createdBy := a.Template.PrincipalID
	if createdBy == "" {
		createdBy = "system"
	}
	_, err = s.db.Exec(ctx, "INSERT INTO automations (id, workspace_id, enabled, trigger_kind, interval_seconds, task_template, created_at, created_by, trigger_spec) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		a.ID, a.WorkspaceID, a.Enabled, string(a.Trigger.Kind), a.Trigger.IntervalSeconds, tmpl, a.CreatedAt, createdBy, spec)
	if err != nil {
		return fmt.Errorf("automation/pg: create %s: %w", a.ID, err)
	}
	return nil
}

const pgAutomationSelectCols = "id, workspace_id, enabled, trigger_kind, interval_seconds, task_template, last_run_id, last_occurrence, last_fired_at, created_at, trigger_spec, consecutive_failures, auto_paused_reason, auto_paused_at, max_fires_per_hour"

func (s *PostgresAutomationStore) List(ctx context.Context) ([]Automation, error) {
	rows, err := s.db.Query(ctx, "SELECT "+pgAutomationSelectCols+" FROM automations ORDER BY created_at")
	if err != nil {
		return nil, fmt.Errorf("automation/pg: list: %w", err)
	}
	defer rows.Close()
	var out []Automation
	for rows.Next() {
		a, err := scanAutomation(rows)
		if err != nil {
			return nil, fmt.Errorf("automation/pg: scan: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PostgresAutomationStore) SetEnabled(ctx context.Context, id string, enabled bool) error {
	var q string
	if enabled {
		q = "UPDATE automations SET enabled = TRUE, consecutive_failures = 0, auto_paused_reason = '', auto_paused_at = NULL, updated_at = NOW() WHERE id = $1"
	} else {
		q = "UPDATE automations SET enabled = FALSE, updated_at = NOW() WHERE id = $1"
	}
	ct, err := s.db.Exec(ctx, q, id)
	if err != nil {
		return fmt.Errorf("automation/pg: set enabled %s: %w", id, err)
	}
	if ct.RowsAffected() == 0 {
		return fmt.Errorf("automation %s not found", id)
	}
	return nil
}

// RecordRunOutcome updates consecutive_failures and auto-pauses the automation
// (updating both auto_paused_* and legacy last_status/last_error columns) once
// the failure or quota threshold is reached.
func (s *PostgresAutomationStore) RecordRunOutcome(ctx context.Context, id string, succeeded bool, isQuota bool, maxFailures, maxQuotaFailures int, reason string, now time.Time) (bool, error) {
	if succeeded {
		_, err := s.db.Exec(ctx,
			"UPDATE automations SET consecutive_failures = 0, last_status = 'completed', last_error = '', updated_at = NOW() WHERE id = $1",
			id,
		)
		return false, err
	}
	threshold := maxFailures
	if isQuota && maxQuotaFailures > 0 && (threshold <= 0 || maxQuotaFailures < threshold) {
		threshold = maxQuotaFailures
	}
	if threshold <= 0 {
		threshold = DefaultMaxConsecutiveFailures
	}
	var paused bool
	err := s.db.QueryRow(ctx, `
		UPDATE automations
		   SET consecutive_failures = consecutive_failures + 1,
		       enabled = CASE WHEN enabled AND (consecutive_failures + 1) >= $2 THEN FALSE ELSE enabled END,
		       auto_paused_reason = CASE WHEN enabled AND (consecutive_failures + 1) >= $2 THEN $3 ELSE auto_paused_reason END,
		       auto_paused_at = CASE WHEN enabled AND (consecutive_failures + 1) >= $2 THEN $4 ELSE auto_paused_at END,
		       last_status = CASE WHEN enabled AND (consecutive_failures + 1) >= $2 THEN 'auto_paused' ELSE 'failed' END,
		       last_error = CASE WHEN enabled AND (consecutive_failures + 1) >= $2 THEN $3 ELSE last_error END,
		       updated_at = NOW()
		 WHERE id = $1
		 RETURNING (NOT enabled AND auto_paused_at = $4)
	`, id, threshold, reason, now.UTC()).Scan(&paused)
	if err != nil {
		return false, fmt.Errorf("automation/pg: record outcome %s: %w", id, err)
	}
	return paused, nil
}

// ListAutoPaused returns automations currently marked with a non-empty auto_paused_reason.
func (s *PostgresAutomationStore) ListAutoPaused(ctx context.Context) ([]Automation, error) {
	rows, err := s.db.Query(ctx, "SELECT "+pgAutomationSelectCols+" FROM automations WHERE auto_paused_reason <> '' ORDER BY auto_paused_at DESC LIMIT 50")
	if err != nil {
		return nil, fmt.Errorf("automation/pg: list auto_paused: %w", err)
	}
	defer rows.Close()
	var out []Automation
	for rows.Next() {
		a, err := scanAutomation(rows)
		if err != nil {
			return nil, fmt.Errorf("automation/pg: scan auto_paused: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PostgresAutomationStore) MarkFired(ctx context.Context, id, runID, occurrence string, at time.Time) error {
	ct, err := s.db.Exec(ctx, "UPDATE automations SET last_run_id = $2, last_occurrence = $3, last_fired_at = $4, updated_at = NOW() WHERE id = $1", id, runID, occurrence, at)
	if err != nil {
		return fmt.Errorf("automation/pg: mark fired %s: %w", id, err)
	}
	if ct.RowsAffected() == 0 {
		return fmt.Errorf("automation %s not found", id)
	}
	return nil
}

func (s *PostgresAutomationStore) Get(ctx context.Context, id string) (Automation, error) {
	row := s.db.QueryRow(ctx, "SELECT "+pgAutomationSelectCols+" FROM automations WHERE id = $1", id)
	return scanAutomation(row)
}
