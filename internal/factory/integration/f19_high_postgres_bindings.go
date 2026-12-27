package integration

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresWebhookBindingStore resolves connection-bound webhook registrations
// from F21 workspace_connections joined with org_connections (F19-F4). A binding
// is enabled only when the workspace grant is enabled and the org connection is
// active; secrets are never read from the database, only their env/vault/kms
// reference name so SecretResolver can scope them by (workspace, connection).
type PostgresWebhookBindingStore struct {
	pool *pgxpool.Pool
}

func NewPostgresWebhookBindingStore(pool *pgxpool.Pool) *PostgresWebhookBindingStore {
	return &PostgresWebhookBindingStore{pool: pool}
}

var _ WebhookBindingStore = (*PostgresWebhookBindingStore)(nil)

const pgWebhookBindingCols = `oc.id, wc.workspace_id, oc.provider, oc.secret_ref,
	(wc.enabled AND oc.status = 'active')`

type pgBindingScanner interface {
	Scan(dest ...any) error
}

func scanWebhookBinding(row pgBindingScanner) (WebhookBinding, error) {
	var (
		b         WebhookBinding
		secretRef string
		enabled   bool
	)
	if err := row.Scan(&b.ConnectionID, &b.WorkspaceID, &b.Source, &secretRef, &enabled); err != nil {
		return WebhookBinding{}, err
	}
	b.Enabled = enabled
	if idx := strings.IndexByte(secretRef, ':'); idx >= 0 {
		name := secretRef[idx+1:]
		if isSafeSecretName(name) {
			b.SecretName = name
		}
	}
	return b, nil
}

func (s *PostgresWebhookBindingStore) GetByConnection(ctx context.Context, connectionID string) (WebhookBinding, error) {
	if s == nil || s.pool == nil || !IsValidConnectionID(connectionID) {
		return WebhookBinding{}, ErrBindingNotFound
	}
	const q = `SELECT ` + pgWebhookBindingCols + `
		FROM workspace_connections wc
		JOIN org_connections oc ON oc.id = wc.connection_id
		WHERE oc.id = $1 AND oc.provider IN ('github','linear','slack','gitlab','azure_devops','jira','teams','microsoft_teams')`
	rows, err := s.pool.Query(ctx, q, connectionID)
	if err != nil {
		return WebhookBinding{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return WebhookBinding{}, err
		}
		return WebhookBinding{}, ErrBindingNotFound
	}
	b, err := scanWebhookBinding(rows)
	if err != nil {
		return WebhookBinding{}, err
	}
	// Multiple workspaces sharing one connection is ambiguous -> fail closed
	// with the same 401 webhook_unverified as an unknown connection.
	if rows.Next() {
		return WebhookBinding{}, ErrBindingNotFound
	}
	if err := rows.Err(); err != nil {
		return WebhookBinding{}, err
	}
	if !b.Enabled {
		return WebhookBinding{}, ErrBindingNotFound
	}
	return b, nil
}

func (s *PostgresWebhookBindingStore) ListBySource(ctx context.Context, source string) ([]WebhookBinding, error) {
	if s == nil || s.pool == nil || !IsValidSourceName(source) {
		return nil, nil
	}
	const q = `SELECT ` + pgWebhookBindingCols + `
		FROM workspace_connections wc
		JOIN org_connections oc ON oc.id = wc.connection_id
		WHERE oc.provider = $1 AND wc.enabled AND oc.status = 'active'
		ORDER BY oc.id, wc.workspace_id`
	rows, err := s.pool.Query(ctx, q, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookBinding
	for rows.Next() {
		b, serr := scanWebhookBinding(rows)
		if serr != nil {
			return nil, serr
		}
		if b.Enabled {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}
