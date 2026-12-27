package preview

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MemoryStore is the deterministic in-memory store for upstreams and targets.
type MemoryStore struct {
	mu        sync.Mutex
	upstreams map[string]Upstream // ws\x00id -> upstream
	targets   map[string]Target   // artifactID -> target
	now       func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{upstreams: map[string]Upstream{}, targets: map[string]Target{}, now: time.Now}
}

func wsKey(parts ...string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\x00"
		}
		out += p
	}
	return out
}

func (s *MemoryStore) RegisterUpstream(_ context.Context, u Upstream) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.ID == "" || u.WorkspaceID == "" || u.BaseURL == "" {
		return ErrInvalidInput
	}
	k := wsKey(u.WorkspaceID, u.ID)
	if _, ok := s.upstreams[k]; ok {
		return ErrInvalidInput
	}
	if u.RegisteredAt.IsZero() && s.now != nil {
		u.RegisteredAt = s.now().UTC()
	}
	s.upstreams[k] = u
	return nil
}

func (s *MemoryStore) GetUpstream(_ context.Context, ws, id string) (Upstream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.upstreams[wsKey(ws, id)]
	if !ok {
		return Upstream{}, ErrUpstreamNotRegistered
	}
	return u, nil
}

func (s *MemoryStore) RegisterTarget(_ context.Context, t Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.targets[t.ArtifactID]; ok {
		return ErrInvalidInput
	}
	if t.CreatedAt.IsZero() && s.now != nil {
		t.CreatedAt = s.now().UTC()
	}
	s.targets[t.ArtifactID] = t
	return nil
}

func (s *MemoryStore) GetTarget(_ context.Context, artifactID string) (Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.targets[artifactID]
	if !ok {
		return Target{}, ErrNotFound
	}
	return t, nil
}

func (s *MemoryStore) SaveTarget(_ context.Context, t Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.targets[t.ArtifactID]; !ok {
		return ErrNotFound
	}
	s.targets[t.ArtifactID] = t
	return nil
}

// PostgresStore persists target scope/publish state in 0021.artifacts.meta
// (no migration outside 0023 §4). Registered upstreams are runtime-held by the
// sandbox/tunnel registrar (same lifecycle as the sandbox process).
type PostgresStore struct {
	pool      *pgxpool.Pool
	mu        sync.Mutex
	upstreams map[string]Upstream
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool, upstreams: map[string]Upstream{}}
}

func (s *PostgresStore) RegisterUpstream(_ context.Context, u Upstream) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.ID == "" || u.WorkspaceID == "" || u.BaseURL == "" {
		return ErrInvalidInput
	}
	k := wsKey(u.WorkspaceID, u.ID)
	if _, ok := s.upstreams[k]; ok {
		return ErrInvalidInput
	}
	if u.RegisteredAt.IsZero() {
		u.RegisteredAt = time.Now().UTC()
	}
	s.upstreams[k] = u
	return nil
}

func (s *PostgresStore) GetUpstream(_ context.Context, ws, id string) (Upstream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ws != "" {
		u, ok := s.upstreams[wsKey(ws, id)]
		if !ok {
			return Upstream{}, ErrUpstreamNotRegistered
		}
		return u, nil
	}
	// When called with empty ws (e.g. tunnel-ID-only lookup from preview proxy),
	// resolve uniquely by upstream ID across registered upstreams.
	var found Upstream
	matches := 0
	for _, u := range s.upstreams {
		if u.ID == id {
			found = u
			matches++
		}
	}
	if matches != 1 {
		return Upstream{}, ErrUpstreamNotRegistered
	}
	return found, nil
}

func (s *PostgresStore) RegisterTarget(ctx context.Context, t Target) error {
	return s.saveTarget(ctx, t, true)
}

func (s *PostgresStore) SaveTarget(ctx context.Context, t Target) error {
	return s.saveTarget(ctx, t, false)
}

func (s *PostgresStore) saveTarget(ctx context.Context, t Target, create bool) error {
	patch := map[string]any{
		"_preview_scope": t.Scope, "_preview_upstream_id": t.UpstreamID,
		"_preview_creator_id": t.CreatorID, "_preview_enabled": t.Enabled,
	}
	if t.PublishedBy != "" {
		patch["_preview_published_by"] = t.PublishedBy
	}
	meta, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	var tag pgconn.CommandTag
	if create {
		tag, err = s.pool.Exec(ctx, `UPDATE artifacts SET meta = meta || $3::jsonb
			WHERE id=$1 AND workspace_id=$2`, t.ArtifactID, t.WorkspaceID, meta)
	} else {
		tag, err = s.pool.Exec(ctx, `UPDATE artifacts SET meta = meta || $3::jsonb
			WHERE id=$1 AND workspace_id=$2 AND meta ? '_preview_scope'`, t.ArtifactID, t.WorkspaceID, meta)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if create {
			return ErrNotFound
		}
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) GetTarget(ctx context.Context, artifactID string) (Target, error) {
	var workspaceID string
	var meta []byte
	err := s.pool.QueryRow(ctx, `SELECT workspace_id, meta FROM artifacts
		WHERE id=$1 AND meta ? '_preview_scope'`, artifactID).Scan(&workspaceID, &meta)
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, err
	}
	var m map[string]any
	if err := json.Unmarshal(meta, &m); err != nil {
		return Target{}, err
	}
	scope, _ := m["_preview_scope"].(string)
	upstreamID, _ := m["_preview_upstream_id"].(string)
	creatorID, _ := m["_preview_creator_id"].(string)
	publishedBy, _ := m["_preview_published_by"].(string)
	enabled, _ := m["_preview_enabled"].(bool)
	return Target{
		ArtifactID: artifactID, WorkspaceID: workspaceID, CreatorID: creatorID,
		UpstreamID: upstreamID, Scope: scope, PublishedBy: publishedBy, Enabled: enabled,
	}, nil
}
