package webhooks

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MemoryStore is the deterministic in-memory implementation of Store.
type MemoryStore struct {
	mu   sync.Mutex
	rows map[string]Webhook
	now  func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{rows: map[string]Webhook{}, now: time.Now}
}

func (s *MemoryStore) Create(_ context.Context, w Webhook) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[w.ID]; ok {
		return ErrInvalidInput
	}
	if w.CreatedAt.IsZero() && s.now != nil {
		w.CreatedAt = s.now().UTC()
	}
	s.rows[w.ID] = w
	return nil
}

func (s *MemoryStore) Get(_ context.Context, ws, id string) (Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.rows[id]
	if !ok || w.WorkspaceID != ws {
		return Webhook{}, ErrNotFound
	}
	return w, nil
}

func (s *MemoryStore) List(_ context.Context, ws string) ([]Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Webhook{}
	for _, w := range s.rows {
		if w.WorkspaceID == ws {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryStore) SetEnabled(_ context.Context, ws, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.rows[id]
	if !ok || w.WorkspaceID != ws {
		return ErrNotFound
	}
	w.Enabled = enabled
	s.rows[id] = w
	return nil
}

func (s *MemoryStore) Delete(_ context.Context, ws, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.rows[id]
	if !ok || w.WorkspaceID != ws {
		return ErrNotFound
	}
	delete(s.rows, id)
	return nil
}

// PostgresStore persists 0023.outbound_webhooks.
type PostgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

const selectWebhookCols = `id, workspace_id, target_url, event_types, secret_ref, enabled, created_by, created_at`

func scanWebhook(row interface{ Scan(...any) error }) (Webhook, error) {
	var w Webhook
	var events []string
	err := row.Scan(&w.ID, &w.WorkspaceID, &w.TargetURL, &events, &w.SecretRef,
		&w.Enabled, &w.CreatedBy, &w.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Webhook{}, ErrNotFound
	}
	w.EventTypes = events
	return w, err
}

func (s *PostgresStore) Create(ctx context.Context, w Webhook) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO outbound_webhooks
		(id, workspace_id, target_url, event_types, secret_ref, enabled, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		w.ID, w.WorkspaceID, w.TargetURL, w.EventTypes, w.SecretRef,
		w.Enabled, w.CreatedBy, w.CreatedAt)
	return err
}

func (s *PostgresStore) Get(ctx context.Context, ws, id string) (Webhook, error) {
	return scanWebhook(s.pool.QueryRow(ctx, `SELECT `+selectWebhookCols+
		` FROM outbound_webhooks WHERE workspace_id=$1 AND id=$2`, ws, id))
}

func (s *PostgresStore) List(ctx context.Context, ws string) ([]Webhook, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectWebhookCols+
		` FROM outbound_webhooks WHERE workspace_id=$1 ORDER BY id`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		w, e := scanWebhook(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *PostgresStore) SetEnabled(ctx context.Context, ws, id string, enabled bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE outbound_webhooks SET enabled=$3 WHERE workspace_id=$1 AND id=$2`,
		ws, id, enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) Delete(ctx context.Context, ws, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM outbound_webhooks WHERE workspace_id=$1 AND id=$2`, ws, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
