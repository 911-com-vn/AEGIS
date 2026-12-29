package opsrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	DefaultFinanceProviderID = "finance_records"
	defaultMaxQueryRows      = 50
	hardMaxQueryRows         = 100
)

var validTableSlugRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// WorkspaceDataProviderConfig configures a read-only Postgres adapter backed by
// AEGIS F21 workspace business tables (ws_tables + ws_records).
type WorkspaceDataProviderConfig struct {
	ID                string
	Name              string
	Department        string
	TablePrefix       string
	AllowedPrincipals []string
	QueryTimeout      time.Duration
	MaxRows           int
	// Authorizer optionally overrides or adds caller authorization checks.
	Authorizer func(ctx context.Context, workspaceID, principalID string) error
}

// WorkspaceDataProvider is the first real AG-23 business ContextProvider.
// It queries F21 ws_tables + ws_records strictly inside a Postgres READ ONLY
// transaction with statement_timeout, workspace scoping, department scoping,
// and table-level access_policy checks.
type WorkspaceDataProvider struct {
	pool *pgxpool.Pool
	cfg  WorkspaceDataProviderConfig
}

// NewWorkspaceDataProvider constructs a read-only Postgres ContextProvider.
func NewWorkspaceDataProvider(pool *pgxpool.Pool, cfg WorkspaceDataProviderConfig) *WorkspaceDataProvider {
	if strings.TrimSpace(cfg.ID) == "" {
		cfg.ID = DefaultFinanceProviderID
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "Finance & Accounting Records (Read-Only)"
	}
	if strings.TrimSpace(cfg.Department) == "" {
		cfg.Department = "finance"
	}
	if cfg.QueryTimeout <= 0 {
		cfg.QueryTimeout = DefaultQueryTimeout
	}
	if cfg.MaxRows <= 0 || cfg.MaxRows > hardMaxQueryRows {
		cfg.MaxRows = defaultMaxQueryRows
	}
	cleaned := make([]string, 0, len(cfg.AllowedPrincipals))
	for _, p := range cfg.AllowedPrincipals {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	cfg.AllowedPrincipals = cleaned
	return &WorkspaceDataProvider{pool: pool, cfg: cfg}
}

// NewFinanceWorkspaceProvider constructs the default Finance / Accounting
// department read-only adapter ("finance_records") scoped to finance_* tables
// or tables tagged with access_policy.department == "finance".
func NewFinanceWorkspaceProvider(pool *pgxpool.Pool, allowedPrincipals []string) *WorkspaceDataProvider {
	return NewWorkspaceDataProvider(pool, WorkspaceDataProviderConfig{
		ID:                DefaultFinanceProviderID,
		Name:              "Finance & Accounting Records (Read-Only)",
		Department:        "finance",
		TablePrefix:       "finance_",
		AllowedPrincipals: allowedPrincipals,
		QueryTimeout:      DefaultQueryTimeout,
		MaxRows:           defaultMaxQueryRows,
	})
}

func (p *WorkspaceDataProvider) Spec() ContextProviderSpec {
	return ContextProviderSpec{
		ID:           p.cfg.ID,
		Name:         p.cfg.Name,
		Mode:         ContextModeAgent,
		Read:         true,
		Write:        false, // strictly read-only
		QueryTimeout: p.cfg.QueryTimeout,
	}
}

func (p *WorkspaceDataProvider) Authorize(ctx context.Context, workspaceID, principalID string) error {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(principalID) == "" {
		return errors.New("workspace_id and principal_id are required")
	}
	if p.cfg.Authorizer != nil {
		if err := p.cfg.Authorizer(ctx, workspaceID, principalID); err != nil {
			return err
		}
	}
	if len(p.cfg.AllowedPrincipals) > 0 && !slices.Contains(p.cfg.AllowedPrincipals, principalID) {
		return fmt.Errorf("principal %q is not authorized for %s", principalID, p.cfg.ID)
	}
	return nil
}

type tableAccessPolicy struct {
	Department        string   `json:"department"`
	AllowedPrincipals []string `json:"allowed_principals"`
}

func (p *WorkspaceDataProvider) tableAllowedForDept(slug string, policy tableAccessPolicy) bool {
	if p.cfg.TablePrefix == "" && p.cfg.Department == "" {
		return true
	}
	if p.cfg.TablePrefix != "" && strings.HasPrefix(slug, p.cfg.TablePrefix) {
		return true
	}
	if p.cfg.Department != "" && strings.EqualFold(strings.TrimSpace(policy.Department), p.cfg.Department) {
		return true
	}
	return false
}

func tableAllowedForPrincipal(principalID string, policy tableAccessPolicy) bool {
	if len(policy.AllowedPrincipals) == 0 {
		return true
	}
	return slices.Contains(policy.AllowedPrincipals, principalID)
}

func parseTablePolicy(raw []byte) tableAccessPolicy {
	var pol tableAccessPolicy
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &pol)
	}
	return pol
}

func paramString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	v, ok := params[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func paramInt(params map[string]any, key string, def, max int) int {
	if params == nil {
		return def
	}
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	var n int
	switch x := v.(type) {
	case int:
		n = x
	case int64:
		n = int(x)
	case float64:
		n = int(x)
	case json.Number:
		if parsed, err := x.Int64(); err == nil {
			n = int(parsed)
		}
	default:
		return def
	}
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func hasWriteIntent(params map[string]any) bool {
	for _, key := range []string{"mode", "action", "operation", "sql"} {
		val := strings.ToLower(paramString(params, key))
		if val == "" {
			continue
		}
		for _, bad := range []string{"write", "insert", "update", "delete", "drop", "alter", "truncate", "upsert"} {
			if strings.Contains(val, bad) {
				return true
			}
		}
	}
	return false
}

func (p *WorkspaceDataProvider) Query(ctx context.Context, req QueryRequest) (QueryAnswer, error) {
	if p.pool == nil {
		return QueryAnswer{}, errors.New("workspace data provider pool not configured")
	}
	if hasWriteIntent(req.Params) {
		return QueryAnswer{}, ErrContextReadOnly
	}

	ws := strings.TrimSpace(req.WorkspaceID)
	principal := strings.TrimSpace(req.PrincipalID)
	tableSlug := paramString(req.Params, "table")
	search := paramString(req.Params, "search")
	if search == "" {
		// Fall back to Question as a lightweight keyword filter only when a
		// specific table is requested and search wasn't explicitly set.
		q := strings.TrimSpace(req.Question)
		if tableSlug != "" && q != "" && !strings.EqualFold(q, "list") && !strings.EqualFold(q, "all") && !strings.Contains(q, " ") {
			search = q
		}
	}
	limit := paramInt(req.Params, "limit", p.cfg.MaxRows, hardMaxQueryRows)

	var filterJSON []byte
	if req.Params != nil {
		if f, ok := req.Params["filter"]; ok && f != nil {
			m, ok := f.(map[string]any)
			if !ok {
				return QueryAnswer{}, fmt.Errorf("%w: filter must be a JSON object", ErrContextInvalidQuery)
			}
			b, err := json.Marshal(m)
			if err != nil {
				return QueryAnswer{}, fmt.Errorf("%w: invalid filter: %v", ErrContextInvalidQuery, err)
			}
			filterJSON = b
		}
	}

	// Open a strictly READ ONLY transaction with a local statement_timeout so
	// Postgres enforces both immutability and execution bounds at the DB layer.
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return QueryAnswer{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	timeoutMS := int64(p.cfg.QueryTimeout / time.Millisecond)
	if timeoutMS <= 0 {
		timeoutMS = int64(DefaultQueryTimeout / time.Millisecond)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", timeoutMS)); err != nil {
		return QueryAnswer{}, err
	}

	if tableSlug == "" {
		return p.queryDepartmentOverview(ctx, tx, ws, principal, search, limit)
	}
	if !validTableSlugRe.MatchString(tableSlug) {
		return QueryAnswer{}, fmt.Errorf("%w: invalid table slug %q", ErrContextInvalidQuery, tableSlug)
	}
	return p.querySingleTable(ctx, tx, ws, principal, tableSlug, search, filterJSON, limit)
}

func (p *WorkspaceDataProvider) queryDepartmentOverview(
	ctx context.Context,
	tx pgx.Tx,
	ws, principal, search string,
	limit int,
) (QueryAnswer, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, slug, display_name, schema_version, access_policy
		FROM ws_tables
		WHERE workspace_id = $1
		ORDER BY slug ASC
	`, ws)
	if err != nil {
		return QueryAnswer{}, err
	}
	defer rows.Close()

	type tblMeta struct {
		id          string
		slug        string
		displayName string
		schemaVer   int
	}
	var allowed []tblMeta
	for rows.Next() {
		var m tblMeta
		var rawPol []byte
		if err := rows.Scan(&m.id, &m.slug, &m.displayName, &m.schemaVer, &rawPol); err != nil {
			return QueryAnswer{}, err
		}
		pol := parseTablePolicy(rawPol)
		if !p.tableAllowedForDept(m.slug, pol) {
			continue
		}
		if !tableAllowedForPrincipal(principal, pol) {
			continue
		}
		allowed = append(allowed, m)
	}
	if err := rows.Err(); err != nil {
		return QueryAnswer{}, err
	}

	// If no search keyword is given, return the catalog of accessible department tables.
	if search == "" {
		out := make([]map[string]any, 0, len(allowed))
		truncated := false
		for i, m := range allowed {
			if i >= limit {
				truncated = true
				break
			}
			out = append(out, map[string]any{
				"table_id":       m.id,
				"table":          m.slug,
				"display_name":   m.displayName,
				"schema_version": m.schemaVer,
				"department":     p.cfg.Department,
			})
		}
		return QueryAnswer{
			ProviderID: p.cfg.ID,
			Summary:    fmt.Sprintf("Found %d %s table(s) in workspace %s", len(out), p.cfg.Department, ws),
			Rows:       out,
			Truncated:  truncated,
		}, nil
	}

	if len(allowed) == 0 {
		return QueryAnswer{
			ProviderID: p.cfg.ID,
			Summary:    fmt.Sprintf("No accessible %s tables in workspace %s", p.cfg.Department, ws),
			Rows:       []map[string]any{},
		}, nil
	}

	tableIDs := make([]string, len(allowed))
	slugByID := make(map[string]string, len(allowed))
	for i, m := range allowed {
		tableIDs[i] = m.id
		slugByID[m.id] = m.slug
	}

	recRows, err := tx.Query(ctx, `
		SELECT id, table_id, data, version, updated_at
		FROM ws_records
		WHERE workspace_id = $1
		  AND table_id = ANY($2)
		  AND data::text ILIKE $3
		ORDER BY updated_at DESC
		LIMIT $4
	`, ws, tableIDs, "%"+escapeLike(search)+"%", limit+1)
	if err != nil {
		return QueryAnswer{}, err
	}
	defer recRows.Close()

	out, truncated, err := scanRecordRows(recRows, slugByID, limit)
	if err != nil {
		return QueryAnswer{}, err
	}
	return QueryAnswer{
		ProviderID: p.cfg.ID,
		Summary:    fmt.Sprintf("Matched %d record(s) across %d %s table(s) for %q", len(out), len(allowed), p.cfg.Department, search),
		Rows:       out,
		Truncated:  truncated,
	}, nil
}

func (p *WorkspaceDataProvider) querySingleTable(
	ctx context.Context,
	tx pgx.Tx,
	ws, principal, tableSlug, search string,
	filterJSON []byte,
	limit int,
) (QueryAnswer, error) {
	var tableID, displayName string
	var rawPol []byte
	err := tx.QueryRow(ctx, `
		SELECT id, display_name, access_policy
		FROM ws_tables
		WHERE workspace_id = $1 AND slug = $2
	`, ws, tableSlug).Scan(&tableID, &displayName, &rawPol)
	if errors.Is(err, pgx.ErrNoRows) {
		return QueryAnswer{
			ProviderID: p.cfg.ID,
			Summary:    fmt.Sprintf("Table %q not found in workspace %s", tableSlug, ws),
			Rows:       []map[string]any{},
		}, nil
	}
	if err != nil {
		return QueryAnswer{}, err
	}

	pol := parseTablePolicy(rawPol)
	if !p.tableAllowedForDept(tableSlug, pol) {
		return QueryAnswer{}, fmt.Errorf("%w: table %q is outside department %q", ErrContextUnauthorized, tableSlug, p.cfg.Department)
	}
	if !tableAllowedForPrincipal(principal, pol) {
		return QueryAnswer{}, fmt.Errorf("%w: principal %q lacks read access to table %q", ErrContextUnauthorized, principal, tableSlug)
	}

	var args []any
	args = append(args, ws, tableID)
	where := "workspace_id = $1 AND table_id = $2"
	if search != "" {
		args = append(args, "%"+escapeLike(search)+"%")
		where += fmt.Sprintf(" AND data::text ILIKE $%d", len(args))
	}
	if len(filterJSON) > 0 {
		args = append(args, string(filterJSON))
		where += fmt.Sprintf(" AND data @> $%d::jsonb", len(args))
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT id, table_id, data, version, updated_at
		FROM ws_records
		WHERE %s
		ORDER BY updated_at DESC
		LIMIT $%d
	`, where, len(args))

	recRows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return QueryAnswer{}, err
	}
	defer recRows.Close()

	out, truncated, err := scanRecordRows(recRows, map[string]string{tableID: tableSlug}, limit)
	if err != nil {
		return QueryAnswer{}, err
	}
	return QueryAnswer{
		ProviderID: p.cfg.ID,
		Summary:    fmt.Sprintf("Returned %d record(s) from %s (%s)", len(out), tableSlug, displayName),
		Rows:       out,
		Truncated:  truncated,
	}, nil
}

func scanRecordRows(rows pgx.Rows, slugByID map[string]string, limit int) ([]map[string]any, bool, error) {
	out := make([]map[string]any, 0, min(limit, 32))
	truncated := false
	for rows.Next() {
		var id, tableID string
		var rawData []byte
		var version int
		var updatedAt time.Time
		if err := rows.Scan(&id, &tableID, &rawData, &version, &updatedAt); err != nil {
			return nil, false, err
		}
		if len(out) >= limit {
			truncated = true
			continue
		}
		data := map[string]any{}
		if len(rawData) > 0 {
			_ = json.Unmarshal(rawData, &data)
		}
		out = append(out, map[string]any{
			"id":         id,
			"table":      slugByID[tableID],
			"version":    version,
			"updated_at": updatedAt.UTC().Format(time.RFC3339),
			"data":       data,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
