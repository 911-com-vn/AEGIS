package router

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OpsPGStore provides real Postgres persistence for migrations 0024–0027
// (agent_notification_levels, diagnostic_bundle_records, auth_event_journal,
// node_machine_metrics, and TTL retention pruning).
type OpsPGStore struct {
	pool *pgxpool.Pool
}

func NewOpsPGStore(pool *pgxpool.Pool) *OpsPGStore {
	if pool == nil {
		return nil
	}
	return &OpsPGStore{pool: pool}
}

func (s *OpsPGStore) GetNotificationLevel(ctx context.Context, agentID string) (string, error) {
	var level string
	err := s.pool.QueryRow(ctx,
		`SELECT level FROM agent_notification_levels WHERE agent_id = $1`,
		agentID,
	).Scan(&level)
	if err != nil {
		return "all", err
	}
	return normalizeNotificationLevel(level), nil
}

func (s *OpsPGStore) SetNotificationLevel(ctx context.Context, agentID, level string) (string, error) {
	n := normalizeNotificationLevel(level)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO agent_notification_levels (agent_id, level, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (agent_id) DO UPDATE SET level = EXCLUDED.level, updated_at = NOW()`,
		agentID, n,
	)
	return n, err
}

func (s *OpsPGStore) RecordDiagnosticBundle(ctx context.Context, bundleID, createdBy string, byteSize int, redacted bool) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO diagnostic_bundle_records (bundle_id, created_by, byte_size, redacted, created_at)
		 VALUES ($1, $2, $3, $4, NOW())`,
		bundleID, createdBy, byteSize, redacted,
	)
	return err
}

func (s *OpsPGStore) RecordAuthEvent(ctx context.Context, ev audit.AuthEvent) error {
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO auth_event_journal (event_type, principal_id, outcome, reason, created_at)
		 VALUES ($1, $2, $3, $4, $5)`,
		ev.EventType, ev.PrincipalID, ev.Outcome, ev.Reason, ev.At,
	)
	return err
}

func (s *OpsPGStore) ListAuthEvents(ctx context.Context, limit int) ([]audit.AuthEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT event_type, principal_id, outcome, COALESCE(reason, ''), created_at
		 FROM auth_event_journal ORDER BY created_at DESC LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []audit.AuthEvent{}
	for rows.Next() {
		var ev audit.AuthEvent
		if err := rows.Scan(&ev.EventType, &ev.PrincipalID, &ev.Outcome, &ev.Reason, &ev.At); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

type NodeMetricRecord struct {
	NodeID        string    `json:"node_id"`
	CPUPct        float64   `json:"cpu_pct"`
	RAMUsedPct    float64   `json:"ram_used_pct"`
	DiskFreeBytes int64     `json:"disk_free_bytes"`
	RecordedAt    time.Time `json:"recorded_at"`
}

func (s *OpsPGStore) RecordNodeMetrics(ctx context.Context, m NodeMetricRecord) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO node_machine_metrics (node_id, cpu_pct, ram_used_pct, disk_free_bytes, recorded_at)
		 VALUES ($1, $2, $3, $4, NOW())`,
		m.NodeID, m.CPUPct, m.RAMUsedPct, m.DiskFreeBytes,
	)
	return err
}

func (s *OpsPGStore) ListNodeMetrics(ctx context.Context, limit int) ([]NodeMetricRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT node_id, cpu_pct, ram_used_pct, disk_free_bytes, recorded_at
		 FROM node_machine_metrics ORDER BY recorded_at DESC LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeMetricRecord{}
	for rows.Next() {
		var m NodeMetricRecord
		if err := rows.Scan(&m.NodeID, &m.CPUPct, &m.RAMUsedPct, &m.DiskFreeBytes, &m.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RunRetentionPrune executes cluster.DefaultRetentionRules plus 0026/0027 TTL
// cleanups against Postgres using hardcoded allow-listed statements.
func (s *OpsPGStore) RunRetentionPrune(ctx context.Context, now time.Time) (map[string]int64, error) {
	deleted := make(map[string]int64)
	for _, r := range cluster.DefaultRetentionRules {
		cutoff := cluster.CutoffForRule(r, now)
		var q string
		switch r.Table {
		case "webhook_call_history":
			q = `DELETE FROM webhook_call_history WHERE created_at < $1`
		case "non_secret_state_snapshots":
			q = `DELETE FROM non_secret_state_snapshots WHERE created_at < $1`
		case "node_machine_metrics":
			q = `DELETE FROM node_machine_metrics WHERE recorded_at < $1`
		default:
			continue
		}
		tag, err := s.pool.Exec(ctx, q, cutoff)
		if err != nil {
			// Skip tables absent on older schemas instead of aborting remaining rules.
			continue
		}
		deleted[r.Table] = tag.RowsAffected()
	}
	cutoff90 := now.UTC().Add(-90 * 24 * time.Hour)
	if tag, err := s.pool.Exec(ctx, `DELETE FROM auth_event_journal WHERE created_at < $1`, cutoff90); err == nil {
		deleted["auth_event_journal"] = tag.RowsAffected()
	}
	if tag, err := s.pool.Exec(ctx, `DELETE FROM diagnostic_bundle_records WHERE created_at < $1`, cutoff90); err == nil {
		deleted["diagnostic_bundle_records"] = tag.RowsAffected()
	}
	return deleted, nil
}
