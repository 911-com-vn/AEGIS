package externalagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store persists External Agents (A2A 1.0) state (DF-11..DF-13).
// Implemented by PostgresStore (migration 0077) and in-memory maps in Service.
type Store interface {
	Create(ctx context.Context, h Head, rev Revision) error
	GetHead(ctx context.Context, agentID string) (Head, error)
	ListHeads(ctx context.Context, workspaces []string) ([]Head, error)
	GetActiveRevision(ctx context.Context, agentID string) (Revision, error)
	SaveRevision(ctx context.Context, agentID string, expectedRevisionNo int, rev Revision) (Head, Revision, error)
	Rebind(ctx context.Context, agentID string) (Head, error)
	DeleteWithTombstone(ctx context.Context, agentID, actor string) error
	IsTombstoned(ctx context.Context, entityKind, entityID string) (bool, error)

	CreateInvocation(ctx context.Context, inv Invocation) (Invocation, error)
	ListInvocations(ctx context.Context, agentID string) ([]Invocation, error)
	GetInvocation(ctx context.Context, agentID, invID string) (Invocation, error)
	UpdateRemoteState(ctx context.Context, agentID, invID, remoteState string) error
	ListPendingReconcile(ctx context.Context, limit int) ([]Invocation, error)
}

// PostgresStore implements Store against migration 0077_external_agents_a2a.sql.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore returns a Postgres-backed External Agents store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	if pool == nil {
		return nil
	}
	return &PostgresStore{pool: pool}
}

var _ Store = (*PostgresStore)(nil)

func (s *PostgresStore) Create(ctx context.Context, h Head, rev Revision) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cardBytes, _ := json.Marshal(rev.Card)
	if len(cardBytes) == 0 {
		cardBytes = []byte("{}")
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO external_agent_heads
    (id, workspace_id, display_name, active_revision_id, enabled, binding_epoch, created_at, updated_at)
VALUES ($1, $2, $3, NULL, $4, $5, $6, $7)`,
		h.ID, h.WorkspaceID, h.DisplayName, h.Enabled, h.BindingEpoch, h.CreatedAt, h.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO external_agent_revisions
    (id, agent_id, revision_no, endpoint_url, auth_kind, secret_ref, card_json, saved_by, saved_at, verified_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		rev.ID, h.ID, rev.RevisionNo, rev.EndpointURL, rev.AuthKind, rev.SecretRef, cardBytes, rev.SavedBy, rev.SavedAt, rev.VerifiedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
UPDATE external_agent_heads SET active_revision_id = $2 WHERE id = $1`, h.ID, rev.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) IsTombstoned(ctx context.Context, entityKind, entityID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM data_tombstones WHERE entity_kind = $1 AND entity_id = $2)`,
		entityKind, entityID).Scan(&exists)
	return exists, err
}

func (s *PostgresStore) GetHead(ctx context.Context, agentID string) (Head, error) {
	if dead, err := s.IsTombstoned(ctx, "external_agent", agentID); err == nil && dead {
		return Head{}, ErrTombstoned
	}
	var h Head
	var activeRevID *string
	err := s.pool.QueryRow(ctx, `
SELECT h.id, h.workspace_id, h.display_name, h.active_revision_id,
       COALESCE(r.revision_no, 0), h.enabled, h.binding_epoch, h.created_at, h.updated_at
FROM external_agent_heads h
LEFT JOIN external_agent_revisions r ON r.id = h.active_revision_id
WHERE h.id = $1`, agentID).Scan(
		&h.ID, &h.WorkspaceID, &h.DisplayName, &activeRevID,
		&h.ActiveRevisionNo, &h.Enabled, &h.BindingEpoch, &h.CreatedAt, &h.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Head{}, ErrNotFound
	}
	if err != nil {
		return Head{}, err
	}
	if activeRevID != nil {
		h.ActiveRevisionID = *activeRevID
	}
	return h, nil
}

func (s *PostgresStore) ListHeads(ctx context.Context, workspaces []string) ([]Head, error) {
	if len(workspaces) == 0 {
		return []Head{}, nil
	}
	rows, err := s.pool.Query(ctx, `
SELECT h.id, h.workspace_id, h.display_name, h.active_revision_id,
       COALESCE(r.revision_no, 0), h.enabled, h.binding_epoch, h.created_at, h.updated_at
FROM external_agent_heads h
LEFT JOIN external_agent_revisions r ON r.id = h.active_revision_id
WHERE h.workspace_id = ANY($1::text[])
  AND NOT EXISTS (
      SELECT 1 FROM data_tombstones t
      WHERE t.entity_kind = 'external_agent' AND t.entity_id = h.id
  )
ORDER BY h.updated_at DESC, h.id DESC`, workspaces)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Head, 0)
	for rows.Next() {
		var h Head
		var activeRevID *string
		if err := rows.Scan(
			&h.ID, &h.WorkspaceID, &h.DisplayName, &activeRevID,
			&h.ActiveRevisionNo, &h.Enabled, &h.BindingEpoch, &h.CreatedAt, &h.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if activeRevID != nil {
			h.ActiveRevisionID = *activeRevID
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetActiveRevision(ctx context.Context, agentID string) (Revision, error) {
	var rev Revision
	var cardRaw []byte
	err := s.pool.QueryRow(ctx, `
SELECT r.id, r.agent_id, r.revision_no, r.endpoint_url, r.auth_kind, r.secret_ref,
       r.card_json, r.saved_by, r.saved_at, r.verified_at
FROM external_agent_heads h
JOIN external_agent_revisions r ON r.id = h.active_revision_id
WHERE h.id = $1`, agentID).Scan(
		&rev.ID, &rev.AgentID, &rev.RevisionNo, &rev.EndpointURL, &rev.AuthKind, &rev.SecretRef,
		&cardRaw, &rev.SavedBy, &rev.SavedAt, &rev.VerifiedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Revision{}, ErrNotFound
	}
	if err != nil {
		return Revision{}, err
	}
	rev.HasCred = rev.SecretRef != ""
	if len(cardRaw) > 0 {
		_ = json.Unmarshal(cardRaw, &rev.Card)
	}
	return rev, nil
}

func (s *PostgresStore) SaveRevision(ctx context.Context, agentID string, expectedRevisionNo int, rev Revision) (Head, Revision, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Head{}, Revision{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var dead bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM data_tombstones WHERE entity_kind = 'external_agent' AND entity_id = $1)`,
		agentID).Scan(&dead); err != nil {
		return Head{}, Revision{}, err
	}
	if dead {
		return Head{}, Revision{}, ErrTombstoned
	}

	var h Head
	var activeRevID *string
	err = tx.QueryRow(ctx, `
SELECT h.id, h.workspace_id, h.display_name, h.active_revision_id,
       COALESCE(r.revision_no, 0), h.enabled, h.binding_epoch, h.created_at, h.updated_at
FROM external_agent_heads h
LEFT JOIN external_agent_revisions r ON r.id = h.active_revision_id
WHERE h.id = $1
FOR UPDATE OF h`, agentID).Scan(
		&h.ID, &h.WorkspaceID, &h.DisplayName, &activeRevID,
		&h.ActiveRevisionNo, &h.Enabled, &h.BindingEpoch, &h.CreatedAt, &h.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Head{}, Revision{}, ErrNotFound
	}
	if err != nil {
		return Head{}, Revision{}, err
	}
	if h.ActiveRevisionNo != expectedRevisionNo {
		return Head{}, Revision{}, ErrRevisionConflict
	}

	rev.AgentID = agentID
	rev.RevisionNo = h.ActiveRevisionNo + 1
	rev.HasCred = rev.SecretRef != ""
	cardBytes, _ := json.Marshal(rev.Card)
	if len(cardBytes) == 0 {
		cardBytes = []byte("{}")
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO external_agent_revisions
    (id, agent_id, revision_no, endpoint_url, auth_kind, secret_ref, card_json, saved_by, saved_at, verified_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		rev.ID, rev.AgentID, rev.RevisionNo, rev.EndpointURL, rev.AuthKind, rev.SecretRef, cardBytes, rev.SavedBy, rev.SavedAt, rev.VerifiedAt); err != nil {
		return Head{}, Revision{}, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE external_agent_heads SET active_revision_id = $2, updated_at = $3 WHERE id = $1`,
		agentID, rev.ID, rev.SavedAt); err != nil {
		return Head{}, Revision{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Head{}, Revision{}, err
	}
	h.ActiveRevisionID = rev.ID
	h.ActiveRevisionNo = rev.RevisionNo
	h.UpdatedAt = rev.SavedAt
	return h, rev, nil
}

func (s *PostgresStore) Rebind(ctx context.Context, agentID string) (Head, error) {
	if dead, err := s.IsTombstoned(ctx, "external_agent", agentID); err == nil && dead {
		return Head{}, ErrTombstoned
	}
	var h Head
	var activeRevID *string
	err := s.pool.QueryRow(ctx, `
UPDATE external_agent_heads h
SET binding_epoch = h.binding_epoch + 1, updated_at = NOW()
WHERE h.id = $1
  AND NOT EXISTS (
      SELECT 1 FROM data_tombstones t
      WHERE t.entity_kind = 'external_agent' AND t.entity_id = h.id
  )
RETURNING h.id, h.workspace_id, h.display_name, h.active_revision_id,
          COALESCE((SELECT r.revision_no FROM external_agent_revisions r WHERE r.id = h.active_revision_id), 0),
          h.enabled, h.binding_epoch, h.created_at, h.updated_at`, agentID).Scan(
		&h.ID, &h.WorkspaceID, &h.DisplayName, &activeRevID,
		&h.ActiveRevisionNo, &h.Enabled, &h.BindingEpoch, &h.CreatedAt, &h.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Head{}, ErrNotFound
	}
	if err != nil {
		return Head{}, err
	}
	if activeRevID != nil {
		h.ActiveRevisionID = *activeRevID
	}
	return h, nil
}

func (s *PostgresStore) DeleteWithTombstone(ctx context.Context, agentID, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var wsID string
	err = tx.QueryRow(ctx, `
SELECT workspace_id FROM external_agent_heads WHERE id = $1 FOR UPDATE`, agentID).Scan(&wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO data_tombstones (entity_kind, entity_id, workspace_id, deleted_by, deleted_at)
VALUES ('external_agent', $1, $2, $3, NOW())
ON CONFLICT (entity_kind, entity_id) DO NOTHING`, agentID, wsID, actor); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
UPDATE external_agent_heads SET enabled = FALSE, updated_at = NOW() WHERE id = $1`, agentID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) CreateInvocation(ctx context.Context, inv Invocation) (Invocation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Invocation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var remoteTaskID, traceRef *string
	if inv.RemoteTaskID != "" {
		remoteTaskID = &inv.RemoteTaskID
	}
	if inv.TraceRef != "" {
		traceRef = &inv.TraceRef
	}
	var out Invocation
	var waitStr string
	var gotRemote, gotTrace *string
	err = tx.QueryRow(ctx, `
INSERT INTO external_agent_invocations
    (id, workspace_id, agent_id, revision_id, binding_epoch, remote_task_id,
     local_wait_state, remote_task_state, cancel_outcome, trace_ref, exporter_ack,
     input_tokens, output_tokens, idempotency_key, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
ON CONFLICT (workspace_id, idempotency_key) DO UPDATE SET updated_at = external_agent_invocations.updated_at
RETURNING id, workspace_id, agent_id, revision_id, binding_epoch, remote_task_id,
          local_wait_state, remote_task_state, cancel_outcome, trace_ref, exporter_ack,
          input_tokens, output_tokens, idempotency_key, created_at, updated_at`,
		inv.ID, inv.WorkspaceID, inv.AgentID, inv.RevisionID, inv.BindingEpoch, remoteTaskID,
		string(inv.LocalWaitState), inv.RemoteTaskState, inv.CancelOutcome, traceRef, inv.ExporterAck,
		inv.InputTokens, inv.OutputTokens, inv.IdempotencyKey, inv.CreatedAt, inv.UpdatedAt,
	).Scan(
		&out.ID, &out.WorkspaceID, &out.AgentID, &out.RevisionID, &out.BindingEpoch, &gotRemote,
		&waitStr, &out.RemoteTaskState, &out.CancelOutcome, &gotTrace, &out.ExporterAck,
		&out.InputTokens, &out.OutputTokens, &out.IdempotencyKey, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return Invocation{}, err
	}
	out.LocalWaitState = LocalWaitState(waitStr)
	if gotRemote != nil {
		out.RemoteTaskID = *gotRemote
	}
	if gotTrace != nil {
		out.TraceRef = *gotTrace
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO external_agent_commands (invocation_id, kind, status)
VALUES ($1, 'send', 'pending')
ON CONFLICT (invocation_id, kind) DO NOTHING`, out.ID); err != nil {
		return Invocation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Invocation{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListInvocations(ctx context.Context, agentID string) ([]Invocation, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, workspace_id, agent_id, revision_id, binding_epoch, remote_task_id,
       local_wait_state, remote_task_state, cancel_outcome, trace_ref, exporter_ack,
       input_tokens, output_tokens, idempotency_key, created_at, updated_at
FROM external_agent_invocations
WHERE agent_id = $1
ORDER BY created_at DESC, id DESC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanInvocations(rows)
}

func (s *PostgresStore) GetInvocation(ctx context.Context, agentID, invID string) (Invocation, error) {
	var out Invocation
	var waitStr string
	var gotRemote, gotTrace *string
	err := s.pool.QueryRow(ctx, `
SELECT id, workspace_id, agent_id, revision_id, binding_epoch, remote_task_id,
       local_wait_state, remote_task_state, cancel_outcome, trace_ref, exporter_ack,
       input_tokens, output_tokens, idempotency_key, created_at, updated_at
FROM external_agent_invocations
WHERE agent_id = $1 AND id = $2`, agentID, invID).Scan(
		&out.ID, &out.WorkspaceID, &out.AgentID, &out.RevisionID, &out.BindingEpoch, &gotRemote,
		&waitStr, &out.RemoteTaskState, &out.CancelOutcome, &gotTrace, &out.ExporterAck,
		&out.InputTokens, &out.OutputTokens, &out.IdempotencyKey, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invocation{}, ErrNotFound
	}
	if err != nil {
		return Invocation{}, err
	}
	out.LocalWaitState = LocalWaitState(waitStr)
	if gotRemote != nil {
		out.RemoteTaskID = *gotRemote
	}
	if gotTrace != nil {
		out.TraceRef = *gotTrace
	}
	return out, nil
}

func (s *PostgresStore) UpdateRemoteState(ctx context.Context, agentID, invID, remoteState string) error {
	if dead, err := s.IsTombstoned(ctx, "external_agent", agentID); err == nil && dead {
		return ErrTombstoned
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE external_agent_invocations
SET remote_task_state = $3, updated_at = NOW()
WHERE agent_id = $1 AND id = $2
  AND NOT EXISTS (
      SELECT 1 FROM data_tombstones t
      WHERE t.entity_kind = 'external_agent' AND t.entity_id = $1
  )`, agentID, invID, remoteState)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListPendingReconcile(ctx context.Context, limit int) ([]Invocation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, workspace_id, agent_id, revision_id, binding_epoch, remote_task_id,
       local_wait_state, remote_task_state, cancel_outcome, trace_ref, exporter_ack,
       input_tokens, output_tokens, idempotency_key, created_at, updated_at
FROM external_agent_invocations
WHERE local_wait_state IN ('pending', 'waiting', 'unknown')
ORDER BY updated_at ASC, id ASC
LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanInvocations(rows)
}

func scanInvocations(rows pgx.Rows) ([]Invocation, error) {
	out := make([]Invocation, 0)
	for rows.Next() {
		var inv Invocation
		var waitStr string
		var gotRemote, gotTrace *string
		if err := rows.Scan(
			&inv.ID, &inv.WorkspaceID, &inv.AgentID, &inv.RevisionID, &inv.BindingEpoch, &gotRemote,
			&waitStr, &inv.RemoteTaskState, &inv.CancelOutcome, &gotTrace, &inv.ExporterAck,
			&inv.InputTokens, &inv.OutputTokens, &inv.IdempotencyKey, &inv.CreatedAt, &inv.UpdatedAt,
		); err != nil {
			return nil, err
		}
		inv.LocalWaitState = LocalWaitState(waitStr)
		if gotRemote != nil {
			inv.RemoteTaskID = *gotRemote
		}
		if gotTrace != nil {
			inv.TraceRef = *gotTrace
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func init() {
	// Keep fmt/time referenced cleanly if modified later.
	_ = fmt.Sprintf
	_ = time.UTC
}
