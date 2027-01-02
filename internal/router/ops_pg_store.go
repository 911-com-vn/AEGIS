package router

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
	n, ok := ParseNotificationLevel(level)
	if !ok {
		return "", ErrInvalidNotificationLevel
	}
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
	NodeID                string    `json:"node_id"`
	CPUPct                float64   `json:"cpu_pct"`
	RAMUsedPct            float64   `json:"ram_used_pct"`
	DiskFreeBytes         int64     `json:"disk_free_bytes"`
	ReapedContainersTotal int64     `json:"reaped_containers_total,omitempty"`
	ActiveRuns            *int      `json:"active_runs,omitempty"`
	RecordedAt            time.Time `json:"recorded_at"`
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

// retentionColumn is the timestamp column each retention table is pruned by.
// The names must match the migration DDL: webhook_call_history keeps
// received_at and non_secret_state_snapshots keeps written_at (0024), neither
// has a created_at. Pruning by a column that does not exist failed on every
// run, and the failure was swallowed as "table absent on an older schema", so
// those two tables grew without bound while the log reported a completed prune.
var retentionColumn = map[string]string{
	"webhook_call_history":       "received_at",
	"non_secret_state_snapshots": "written_at",
	"node_machine_metrics":       "recorded_at",
	"auth_event_journal":         "created_at",
	"diagnostic_bundle_records":  "created_at",
	"tool_results":               "created_at",
	"run_events":                 "created_at",
}

// IsAllowedRetentionTable reports whether tableName is in the hardcoded retention allowlist.
func IsAllowedRetentionTable(tableName string) bool {
	_, ok := retentionColumn[tableName]
	return ok
}

// retentionStatement builds the prune statement for one allow-listed table.
// Both table and column come from the maps above, never from a request.
func retentionStatement(table, column string) string {
	return fmt.Sprintf("DELETE FROM %s WHERE %s < $1", table, column)
}

// isUndefinedTable reports whether err is Postgres' "relation does not exist"
// (SQLSTATE 42P01) - the one failure a prune may skip silently, because a
// deployment on an older schema has not created that table yet.
func isUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

// pruneTable deletes rows older than cutoff and records how many went. A
// missing table is skipped; every other failure is returned, so a wrong column
// or a permission problem can no longer masquerade as a clean prune.
func (s *OpsPGStore) pruneTable(ctx context.Context, deleted map[string]int64, table, column string, cutoff time.Time) error {
	tag, err := s.pool.Exec(ctx, retentionStatement(table, column), cutoff)
	if err != nil {
		if isUndefinedTable(err) {
			return nil
		}
		return fmt.Errorf("retention prune %s: %w", table, err)
	}
	deleted[table] = tag.RowsAffected()
	return nil
}

// RunRetentionPrune executes configured retention_policies (0025) overlaid on
// cluster.DefaultRetentionRules plus 0024/0026/0027 TTL cleanups against
// Postgres using hardcoded allow-listed statements.
func (s *OpsPGStore) RunRetentionPrune(ctx context.Context, now time.Time) (map[string]int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	deleted := make(map[string]int64)
	overrides := make(map[string]time.Duration)
	if policies, err := s.ListRetentionPolicies(ctx); err == nil {
		for _, pol := range policies {
			if pol.Enabled && pol.TTLHours > 0 {
				overrides[pol.TableName] = time.Duration(pol.TTLHours) * time.Hour
			}
		}
	}
	defaultTTLs := map[string]time.Duration{
		"auth_event_journal":        90 * 24 * time.Hour,
		"diagnostic_bundle_records": 90 * 24 * time.Hour,
	}
	for _, r := range cluster.DefaultRetentionRules {
		defaultTTLs[r.Table] = r.TTL
	}
	for table, column := range retentionColumn {
		ttl := defaultTTLs[table]
		if ov, ok := overrides[table]; ok && ov > 0 {
			ttl = ov
		}
		if ttl <= 0 {
			ttl = 30 * 24 * time.Hour
		}
		cutoff := cluster.CutoffForRule(cluster.RetentionRule{Table: table, TTL: ttl}, now)
		if err := s.pruneTable(ctx, deleted, table, column, cutoff); err != nil {
			return nil, err
		}
	}
	if n, err := s.PruneExpiredOAuthRelaySessions(ctx, now); err == nil {
		deleted["oauth_relay_sessions"] = n
	} else if !isUndefinedTable(err) {
		return nil, err
	}
	if n, err := s.PruneMessagingIdempotencyKeys(ctx, now); err == nil {
		deleted["messaging_idempotency_keys"] = n
	} else if !isUndefinedTable(err) {
		return nil, err
	}
	return deleted, nil
}

// --- 0024 & 0025 real Postgres repositories ---

type PGRunFollowup struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	Text      string    `json:"text"`
	Author    string    `json:"author,omitempty"`
	BusyMode  string    `json:"busy_mode"`
	Paused    bool      `json:"paused"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *OpsPGStore) ListRunFollowups(ctx context.Context, runID string) ([]PGRunFollowup, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, run_id, body_text, COALESCE(author,''), busy_mode, paused, created_at
		 FROM run_followup_queue WHERE run_id = $1 ORDER BY created_at ASC`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGRunFollowup{}
	for rows.Next() {
		var it PGRunFollowup
		if err := rows.Scan(&it.ID, &it.RunID, &it.Text, &it.Author, &it.BusyMode, &it.Paused, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) InsertRunFollowup(ctx context.Context, it PGRunFollowup) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO run_followup_queue (id, run_id, body_text, author, busy_mode, paused, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		it.ID, it.RunID, it.Text, it.Author, it.BusyMode, it.Paused, it.CreatedAt,
	)
	return err
}

func (s *OpsPGStore) SetRunFollowupsPaused(ctx context.Context, runID string, paused bool) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE run_followup_queue SET paused = $2 WHERE run_id = $1`,
		runID, paused,
	)
	return err
}

func (s *OpsPGStore) DeleteRunFollowup(ctx context.Context, runID, itemID string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM run_followup_queue WHERE run_id = $1 AND id = $2`,
		runID, itemID,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

type PGApprovalCard struct {
	ApprovalID string    `json:"approval_id"`
	RunID      string    `json:"run_id"`
	Action     string    `json:"action"`
	Summary    string    `json:"summary"`
	State      string    `json:"state"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (s *OpsPGStore) ListOpenApprovalCards(ctx context.Context, runID string) ([]PGApprovalCard, error) {
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Err() error
			Close()
		}
		err error
	)
	if runID != "" {
		rows, err = s.pool.Query(ctx,
			`SELECT approval_id, run_id, action, summary, state, updated_at
			 FROM approval_cards WHERE state = 'open' AND run_id = $1 ORDER BY updated_at DESC`, runID)
	} else {
		rows, err = s.pool.Query(ctx,
			`SELECT approval_id, run_id, action, summary, state, updated_at
			 FROM approval_cards WHERE state = 'open' ORDER BY updated_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGApprovalCard{}
	for rows.Next() {
		var c PGApprovalCard
		if err := rows.Scan(&c.ApprovalID, &c.RunID, &c.Action, &c.Summary, &c.State, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) UpsertApprovalCard(ctx context.Context, c PGApprovalCard) error {
	if c.ApprovalID == "" {
		return nil
	}
	if c.State == "" {
		c.State = "open"
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO approval_cards (approval_id, run_id, action, summary, state, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (approval_id) DO UPDATE SET
		   run_id = EXCLUDED.run_id,
		   action = EXCLUDED.action,
		   summary = EXCLUDED.summary,
		   state = EXCLUDED.state,
		   updated_at = EXCLUDED.updated_at`,
		c.ApprovalID, c.RunID, c.Action, c.Summary, c.State, c.UpdatedAt,
	)
	return err
}

func (s *OpsPGStore) GetMCPAgentGrant(ctx context.Context, agentID, server string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx,
		`SELECT allowed FROM mcp_agent_grants WHERE agent_id = $1 AND server_name = $2`,
		agentID, server,
	).Scan(&allowed)
	return allowed, err
}

func (s *OpsPGStore) SetMCPAgentGrant(ctx context.Context, agentID, server string, allowed bool) error {
	_, _ = s.pool.Exec(ctx,
		`INSERT INTO mcp_servers (name, transport, enabled) VALUES ($1, 'http', TRUE)
		 ON CONFLICT (name) DO NOTHING`,
		server,
	)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO mcp_agent_grants (agent_id, server_name, allowed, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (agent_id, server_name) DO UPDATE SET allowed = EXCLUDED.allowed, updated_at = NOW()`,
		agentID, server, allowed,
	)
	return err
}

type PGWebhookCall struct {
	CallID     string    `json:"call_id"`
	RuleID     string    `json:"rule_id"`
	Source     string    `json:"source"`
	Outcome    string    `json:"outcome"`
	SkipReason string    `json:"skip_reason,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

func (s *OpsPGStore) ListWebhookCalls(ctx context.Context, ruleID string, limit int) ([]PGWebhookCall, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Err() error
			Close()
		}
		err error
	)
	if ruleID != "" {
		rows, err = s.pool.Query(ctx,
			`SELECT call_id, rule_id, source, outcome, COALESCE(skip_reason,''), received_at
			 FROM webhook_call_history WHERE rule_id = $1 ORDER BY received_at DESC LIMIT $2`, ruleID, limit)
	} else {
		rows, err = s.pool.Query(ctx,
			`SELECT call_id, rule_id, source, outcome, COALESCE(skip_reason,''), received_at
			 FROM webhook_call_history ORDER BY received_at DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGWebhookCall{}
	for rows.Next() {
		var w PGWebhookCall
		if err := rows.Scan(&w.CallID, &w.RuleID, &w.Source, &w.Outcome, &w.SkipReason, &w.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) RecordWebhookCall(ctx context.Context, w PGWebhookCall) error {
	if w.CallID == "" {
		return nil
	}
	if w.Outcome != "accepted" && w.Outcome != "skipped" && w.Outcome != "failed" {
		w.Outcome = "failed"
	}
	if w.ReceivedAt.IsZero() {
		w.ReceivedAt = time.Now().UTC()
	}
	var skip *string
	if w.SkipReason != "" {
		skip = &w.SkipReason
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO webhook_call_history (call_id, rule_id, source, outcome, skip_reason, received_at)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (call_id) DO NOTHING`,
		w.CallID, w.RuleID, w.Source, w.Outcome, skip, w.ReceivedAt,
	)
	return err
}

// AcquireRelayFence atomically increments the monotonic fence_token in Postgres 0025 relay_fences.
func (s *OpsPGStore) AcquireRelayFence(ctx context.Context, nodeID, gatewayID string) (int64, error) {
	var token int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO relay_fences (node_id, gateway_id, fence_token, updated_at)
		 VALUES ($1, $2, 1, NOW())
		 ON CONFLICT (node_id) DO UPDATE SET
		     gateway_id = EXCLUDED.gateway_id,
		     fence_token = relay_fences.fence_token + 1,
		     updated_at = NOW()
		 RETURNING fence_token`,
		nodeID, gatewayID,
	).Scan(&token)
	return token, err
}

func (s *OpsPGStore) CountOpsTables(ctx context.Context) map[string]int64 {
	counts := map[string]int64{}
	type tableQuery struct {
		name string
		sql  string
	}
	queries := []tableQuery{
		{"agent_notification_levels", `SELECT COUNT(*) FROM agent_notification_levels`},
		{"diagnostic_bundle_records", `SELECT COUNT(*) FROM diagnostic_bundle_records`},
		{"auth_event_journal", `SELECT COUNT(*) FROM auth_event_journal`},
		{"node_machine_metrics", `SELECT COUNT(*) FROM node_machine_metrics`},
		{"run_followup_queue", `SELECT COUNT(*) FROM run_followup_queue`},
		{"approval_cards", `SELECT COUNT(*) FROM approval_cards`},
		{"mcp_servers", `SELECT COUNT(*) FROM mcp_servers`},
		{"mcp_agent_grants", `SELECT COUNT(*) FROM mcp_agent_grants`},
		{"webhook_call_history", `SELECT COUNT(*) FROM webhook_call_history`},
		{"relay_fences", `SELECT COUNT(*) FROM relay_fences`},
		{"oauth_relay_sessions", `SELECT COUNT(*) FROM oauth_relay_sessions`},
		{"local_skill_revisions", `SELECT COUNT(*) FROM local_skill_revisions`},
		{"local_skill_installs", `SELECT COUNT(*) FROM local_skill_installs`},
		{"branch_claims", `SELECT COUNT(*) FROM branch_claims`},
		{"non_secret_state_snapshots", `SELECT COUNT(*) FROM non_secret_state_snapshots`},
		{"retention_policies", `SELECT COUNT(*) FROM retention_policies`},
		{"messaging_idempotency_keys", `SELECT COUNT(*) FROM messaging_idempotency_keys`},
		{"operator_presence_sessions", `SELECT COUNT(*) FROM operator_presence_sessions`},
	}
	batch := &pgx.Batch{}
	for _, q := range queries {
		batch.Queue(q.sql)
	}
	br := s.pool.SendBatch(ctx, batch)
	defer br.Close()
	for _, q := range queries {
		var n int64
		if err := br.QueryRow().Scan(&n); err == nil {
			counts[q.name] = n
		}
	}
	return counts
}
