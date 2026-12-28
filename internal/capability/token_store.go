package capability

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// ErrTokenNotFound is returned when a capability token record does not exist.
var ErrTokenNotFound = errors.New("capability: token not found")

// TokenRecord stores metadata for an issued capability token (never storing
// the raw signed JWT). Maps directly to db/migrations/0006_capabilities.sql +
// 0008_drop_immutable_triggers.sql + 0031_principals_registry.sql.
type TokenRecord struct {
	TokenID        string    `json:"token_id"`
	IssuerID       string    `json:"issuer_id"`
	IssuerKind     string    `json:"issuer_kind"` // human | agent
	WorkspaceID    string    `json:"workspace_id"`
	SubjectID      string    `json:"subject_id"`
	SubjectKind    string    `json:"subject_kind"` // human | agent
	Scope          []string  `json:"scope"`
	RiskClass      RiskClass `json:"risk_class"`
	Depth          int       `json:"depth"`
	MaxDepth       int       `json:"max_depth"`
	ParentTokenID  string    `json:"parent_token_id,omitempty"`
	AuthorityChain []string  `json:"authority_chain"`
	ExpiresAt      time.Time `json:"expires_at"`
	Revoked        bool      `json:"revoked"`
	CreatedAt      time.Time `json:"created_at"`
}

func cloneToken(t TokenRecord) TokenRecord {
	t.Scope = append([]string{}, t.Scope...)
	if t.Scope == nil {
		t.Scope = []string{}
	}
	t.AuthorityChain = append([]string{}, t.AuthorityChain...)
	if t.AuthorityChain == nil {
		t.AuthorityChain = []string{}
	}
	return t
}

// TokenStore persists capability token metadata for listing, attenuation, and revocation.
type TokenStore interface {
	Create(ctx context.Context, rec TokenRecord) error
	Get(ctx context.Context, tokenID string) (TokenRecord, error)
	ListBySubject(ctx context.Context, subjectID string) ([]TokenRecord, error)
	Revoke(ctx context.Context, tokenID string) (TokenRecord, error)
}

// MemoryTokenStore is the in-memory fallback when AEGIS_PG_DSN is unset.
type MemoryTokenStore struct {
	mu    sync.RWMutex
	items map[string]TokenRecord
}

func NewMemoryTokenStore() *MemoryTokenStore {
	return &MemoryTokenStore{items: map[string]TokenRecord{}}
}

func (s *MemoryTokenStore) Create(_ context.Context, rec TokenRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	s.items[rec.TokenID] = cloneToken(rec)
	return nil
}

func (s *MemoryTokenStore) Get(_ context.Context, tokenID string) (TokenRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.items[tokenID]
	if !ok {
		return TokenRecord{}, ErrTokenNotFound
	}
	return cloneToken(r), nil
}

func (s *MemoryTokenStore) ListBySubject(_ context.Context, subjectID string) ([]TokenRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TokenRecord, 0, 8)
	for _, r := range s.items {
		if r.SubjectID == subjectID {
			out = append(out, cloneToken(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryTokenStore) Revoke(_ context.Context, tokenID string) (TokenRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[tokenID]
	if !ok {
		return TokenRecord{}, ErrTokenNotFound
	}
	r.Revoked = true
	s.items[tokenID] = cloneToken(r)
	return cloneToken(r), nil
}

// PostgresTokenStore persists capability records in the capabilities table.
type PostgresTokenStore struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresTokenStoreWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresTokenStoreWithDB(db *sql.DB) *PostgresTokenStore {
	return &PostgresTokenStore{db: db, ownsDB: false}
}

func NewPostgresTokenStore(ctx context.Context, dsn string) (*PostgresTokenStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("capability/pg: open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("capability/pg: ping: %w", err)
	}
	return &PostgresTokenStore{db: db, ownsDB: true}, nil
}

func (s *PostgresTokenStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const tokenColumns = `token_id, issuer_id, issuer_kind, workspace_id, subject_id, subject_kind,
	scope, risk_class, depth, max_depth, parent_token_id, authority_chain,
	expires_at, revoked, created_at`

func (s *PostgresTokenStore) Create(ctx context.Context, rec TokenRecord) error {
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	scopeJSON, err := json.Marshal(cloneToken(rec).Scope)
	if err != nil {
		return err
	}
	chainJSON, err := json.Marshal(cloneToken(rec).AuthorityChain)
	if err != nil {
		return err
	}
	var parent any
	if rec.ParentTokenID != "" {
		parent = rec.ParentTokenID
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO capabilities (
			token_id, issuer_id, issuer_kind, workspace_id, subject_id, subject_kind,
			scope, risk_class, depth, max_depth, parent_token_id, authority_chain,
			expires_at, revoked, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,NOW())`,
		rec.TokenID, rec.IssuerID, rec.IssuerKind, rec.WorkspaceID, rec.SubjectID, rec.SubjectKind,
		scopeJSON, string(rec.RiskClass), rec.Depth, rec.MaxDepth, parent, chainJSON,
		rec.ExpiresAt, rec.Revoked, rec.CreatedAt)
	if err != nil {
		return fmt.Errorf("capability/pg: create %s: %w", rec.TokenID, err)
	}
	return nil
}

func (s *PostgresTokenStore) Get(ctx context.Context, tokenID string) (TokenRecord, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM capabilities WHERE token_id = $1`, tokenID)
	rec, err := scanToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenRecord{}, ErrTokenNotFound
	}
	if err != nil {
		return TokenRecord{}, fmt.Errorf("capability/pg: get %s: %w", tokenID, err)
	}
	return rec, nil
}

func (s *PostgresTokenStore) ListBySubject(ctx context.Context, subjectID string) ([]TokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tokenColumns+` FROM capabilities WHERE subject_id = $1 ORDER BY created_at DESC LIMIT 200`, subjectID)
	if err != nil {
		return nil, fmt.Errorf("capability/pg: list %s: %w", subjectID, err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]TokenRecord, 0, 8)
	for rows.Next() {
		rec, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("capability/pg: scan: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *PostgresTokenStore) Revoke(ctx context.Context, tokenID string) (TokenRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		UPDATE capabilities SET revoked = TRUE, updated_at = NOW()
		 WHERE token_id = $1
		RETURNING `+tokenColumns,
		tokenID)
	rec, err := scanToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenRecord{}, ErrTokenNotFound
	}
	if err != nil {
		return TokenRecord{}, fmt.Errorf("capability/pg: revoke %s: %w", tokenID, err)
	}
	return rec, nil
}

type scanTokenRow interface {
	Scan(dest ...any) error
}

func scanToken(r scanTokenRow) (TokenRecord, error) {
	var (
		rec        TokenRecord
		scopeBytes []byte
		rc         string
		parent     sql.NullString
		chainBytes []byte
	)
	err := r.Scan(
		&rec.TokenID, &rec.IssuerID, &rec.IssuerKind, &rec.WorkspaceID, &rec.SubjectID, &rec.SubjectKind,
		&scopeBytes, &rc, &rec.Depth, &rec.MaxDepth, &parent, &chainBytes,
		&rec.ExpiresAt, &rec.Revoked, &rec.CreatedAt,
	)
	if err != nil {
		return TokenRecord{}, err
	}
	rec.RiskClass = RiskClass(rc)
	rec.ParentTokenID = parent.String
	if len(scopeBytes) > 0 {
		_ = json.Unmarshal(scopeBytes, &rec.Scope)
	}
	if len(chainBytes) > 0 {
		_ = json.Unmarshal(chainBytes, &rec.AuthorityChain)
	}
	return cloneToken(rec), nil
}
