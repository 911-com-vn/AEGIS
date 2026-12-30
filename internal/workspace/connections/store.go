package connections

import (
	"context"
	"errors"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func lookupEnv(name string) string { return os.Getenv(name) }

type orgKey struct{ tenant, id string }

// MemoryStore is the deterministic in-memory implementation of Store.
type MemoryStore struct {
	mu     sync.Mutex
	orgs   map[orgKey]OrgConnection
	wconns map[string]WorkspaceConnection // id -> row
	now    func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		orgs: map[orgKey]OrgConnection{}, wconns: map[string]WorkspaceConnection{},
		now: time.Now,
	}
}

func (s *MemoryStore) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *MemoryStore) CreateOrgConnection(_ context.Context, c OrgConnection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := orgKey{c.TenantID, c.ID}
	if _, ok := s.orgs[k]; ok {
		return ErrInvalidInput
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = s.clock()
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = c.CreatedAt
	}
	s.orgs[k] = c
	return nil
}

func (s *MemoryStore) GetOrgConnection(_ context.Context, id string) (OrgConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.orgs {
		if k.id == id {
			return c, nil
		}
	}
	return OrgConnection{}, ErrNotFound
}

func (s *MemoryStore) ListOrgConnections(_ context.Context, tenantID string) ([]OrgConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []OrgConnection{}
	for k, c := range s.orgs {
		if tenantID == "" || k.tenant == tenantID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryStore) UpdateOrgStatus(_ context.Context, id, status, lastError string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.orgs {
		if k.id == id {
			c.Status = status
			c.LastError = lastError
			c.UpdatedAt = s.clock()
			s.orgs[k] = c
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) CreateWorkspaceConnection(_ context.Context, w WorkspaceConnection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.wconns {
		if existing.WorkspaceID == w.WorkspaceID && existing.Alias == w.Alias {
			return ErrInvalidInput
		}
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = s.clock()
	}
	s.wconns[w.ID] = w
	return nil
}

func (s *MemoryStore) GetWorkspaceConnection(_ context.Context, workspaceID, alias string) (WorkspaceConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.wconns {
		if w.WorkspaceID == workspaceID && w.Alias == alias {
			return w, nil
		}
	}
	return WorkspaceConnection{}, ErrNotFound
}

func (s *MemoryStore) ListWorkspaceConnections(_ context.Context, workspaceID string) ([]WorkspaceConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []WorkspaceConnection{}
	for _, w := range s.wconns {
		if w.WorkspaceID == workspaceID {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out, nil
}

func (s *MemoryStore) SetWorkspaceConnectionEnabled(_ context.Context, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.wconns[id]
	if !ok {
		return ErrNotFound
	}
	w.Enabled = enabled
	s.wconns[id] = w
	return nil
}

// PostgresStore persists 0023.org_connections and workspace_connections.
type PostgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

func (s *PostgresStore) CreateOrgConnection(ctx context.Context, c OrgConnection) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO org_connections
		(id, tenant_id, provider, display_name, auth_kind, secret_ref, status, last_error, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,''),$9,$10,$11)`,
		c.ID, c.TenantID, c.Provider, c.DisplayName, c.AuthKind, c.SecretRef, c.Status,
		c.LastError, c.CreatedBy, c.CreatedAt, c.UpdatedAt)
	return err
}

const selectOrgCols = `id, tenant_id, provider, display_name, auth_kind, secret_ref,
	status, COALESCE(last_error,''), created_by, created_at, updated_at`

type scanner interface{ Scan(...any) error }

func scanOrg(row scanner) (OrgConnection, error) {
	var c OrgConnection
	err := row.Scan(&c.ID, &c.TenantID, &c.Provider, &c.DisplayName, &c.AuthKind,
		&c.SecretRef, &c.Status, &c.LastError, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrgConnection{}, ErrNotFound
	}
	return c, err
}

func (s *PostgresStore) GetOrgConnection(ctx context.Context, id string) (OrgConnection, error) {
	return scanOrg(s.pool.QueryRow(ctx, `SELECT `+selectOrgCols+` FROM org_connections WHERE id=$1`, id))
}

func (s *PostgresStore) ListOrgConnections(ctx context.Context, tenantID string) ([]OrgConnection, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if tenantID != "" {
		rows, err = s.pool.Query(ctx, `SELECT `+selectOrgCols+` FROM org_connections
			WHERE tenant_id = $1 ORDER BY id`, tenantID)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT `+selectOrgCols+` FROM org_connections
			ORDER BY id`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrgConnection{}
	for rows.Next() {
		c, err := scanOrg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateOrgStatus(ctx context.Context, id, status, lastError string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE org_connections SET status=$2, last_error=NULLIF($3,''), updated_at=now() WHERE id=$1`,
		id, status, lastError)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) CreateWorkspaceConnection(ctx context.Context, w WorkspaceConnection) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO workspace_connections
		(id, workspace_id, connection_id, alias, enabled, granted_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		w.ID, w.WorkspaceID, w.ConnectionID, w.Alias, w.Enabled, w.GrantedBy, w.CreatedAt)
	return err
}

const selectWConnCols = `id, workspace_id, connection_id, alias, enabled, granted_by, created_at`

func scanWConn(row scanner) (WorkspaceConnection, error) {
	var w WorkspaceConnection
	err := row.Scan(&w.ID, &w.WorkspaceID, &w.ConnectionID, &w.Alias, &w.Enabled, &w.GrantedBy, &w.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkspaceConnection{}, ErrNotFound
	}
	return w, err
}

func (s *PostgresStore) GetWorkspaceConnection(ctx context.Context, workspaceID, alias string) (WorkspaceConnection, error) {
	return scanWConn(s.pool.QueryRow(ctx, `SELECT `+selectWConnCols+
		` FROM workspace_connections WHERE workspace_id=$1 AND alias=$2`, workspaceID, alias))
}

func (s *PostgresStore) ListWorkspaceConnections(ctx context.Context, workspaceID string) ([]WorkspaceConnection, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectWConnCols+
		` FROM workspace_connections WHERE workspace_id=$1 ORDER BY alias`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceConnection{}
	for rows.Next() {
		w, err := scanWConn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *PostgresStore) SetWorkspaceConnectionEnabled(ctx context.Context, id string, enabled bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE workspace_connections SET enabled=$2 WHERE id=$1`, id, enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
