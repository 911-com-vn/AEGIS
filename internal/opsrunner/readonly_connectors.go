package opsrunner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	MaxConnectorQueryTimeout = 60 * time.Second         // hard wall-clock ceiling
	AuthorityUserHeader      = "X-AEGIS-Authority-User" // N5 ABAC authority propagation
)

var (
	connectorIDRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	authorityUserRe = regexp.MustCompile(`^usr_[a-z0-9_]{1,63}$`)
	selectOnlyRe    = regexp.MustCompile(`(?is)^(select|with)\b`)
	forbiddenSQLRe  = regexp.MustCompile(`(?i)\b(insert|update|delete|drop|alter|truncate|create|grant|revoke|copy|call|do|merge|upsert|into|set|reset|begin|commit|rollback|vacuum|lock|listen|notify|prepare|execute|pg_sleep|pg_read_file|pg_ls_dir|lo_import|lo_export|dblink)\b`)
)

// ConnectorSpec declares a read-only business/ERP connector and its hard bounds.
type ConnectorSpec struct {
	ID              string
	ReadOnly, Write bool          // ReadOnly must be true and Write false (fail-closed)
	QueryTimeout    time.Duration // required wall-clock budget, at most MaxConnectorQueryTimeout
	AuthorityUserID string        // usr_* identity propagated downstream (N5 ABAC)
}

// Validate rejects any spec that is not strictly read-only or lacks a usr_* authority.
func (s ConnectorSpec) Validate() error {
	if !s.ReadOnly || s.Write {
		return fmt.Errorf("%w: connector %q must be read-only", ErrContextReadOnly, s.ID)
	}
	if !connectorIDRe.MatchString(s.ID) || s.QueryTimeout <= 0 || s.QueryTimeout > MaxConnectorQueryTimeout || !authorityUserRe.MatchString(s.AuthorityUserID) {
		return fmt.Errorf("%w: invalid spec for connector %q (id, timeout, usr_* authority)", ErrContextInvalidQuery, s.ID)
	}
	return nil
}

// ReadOnlyConnector is also a ContextProvider, so the registry keeps authz, wall-clock timeout and audit.
type ReadOnlyConnector interface {
	ContextProvider
	ConnectorSpec() ConnectorSpec
}
type connectorBase struct{ spec ConnectorSpec }

func (b connectorBase) ConnectorSpec() ConnectorSpec { return b.spec }
func (b connectorBase) Spec() ContextProviderSpec {
	return ContextProviderSpec{ID: b.spec.ID, Read: true, Write: false, QueryTimeout: b.spec.QueryTimeout}
}

// Authorize fails closed: only the connector's own usr_* authority user may read.
func (b connectorBase) Authorize(_ context.Context, workspaceID, principalID string) error {
	if strings.TrimSpace(workspaceID) == "" || principalID != b.spec.AuthorityUserID || !authorityUserRe.MatchString(principalID) {
		return fmt.Errorf("%w: principal %q is not authority user %q for workspace %q", ErrContextUnauthorized, principalID, b.spec.AuthorityUserID, workspaceID)
	}
	return nil
}

type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// DualModeRegistry exposes connectors as one compact query_<source> tool
// (ContextModeAgent) or as per-connector read tools (ContextModeTools).
type DualModeRegistry struct {
	*ProviderRegistry
	mode ContextMode
}

func NewDualModeRegistry(mode ContextMode, audit AuditLogger) *DualModeRegistry {
	if mode != ContextModeTools {
		mode = ContextModeAgent
	}
	return &DualModeRegistry{ProviderRegistry: NewProviderRegistry(audit), mode: mode}
}
func (r *DualModeRegistry) Register(c ReadOnlyConnector) error {
	if err := c.ConnectorSpec().Validate(); err != nil {
		return err
	}
	return r.ProviderRegistry.Register(c)
}
func (r *DualModeRegistry) ToolDefinitions() []ToolDefinition {
	specs := r.Specs() // sorted by ID
	ids := make([]string, len(specs))
	for i, s := range specs {
		ids[i] = s.ID
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"question": map[string]any{"type": "string"}, "params": map[string]any{"type": "object"}}}
	if r.mode == ContextModeAgent {
		return []ToolDefinition{{Name: "query_business_context", Description: "Read-only business context: " + strings.Join(ids, ", "), InputSchema: schema}}
	}
	out := make([]ToolDefinition, 0, len(ids))
	for _, id := range ids {
		out = append(out, ToolDefinition{Name: "read_" + id, Description: "Read-only connector " + id, InputSchema: schema})
	}
	return out
}

type ReadOnlySQLTx interface {
	Exec(ctx context.Context, stmt string) error
	Query(ctx context.Context, stmt string) ([]map[string]any, error)
	Rollback() error
}
type PGReadOnlyViewConnector struct {
	connectorBase
	begin func(ctx context.Context) (ReadOnlySQLTx, error)
}

func NewPGReadOnlyViewConnector(begin func(ctx context.Context) (ReadOnlySQLTx, error), spec ConnectorSpec) *PGReadOnlyViewConnector {
	return &PGReadOnlyViewConnector{connectorBase{spec}, begin}
}
func (c *PGReadOnlyViewConnector) Query(ctx context.Context, req QueryRequest) (QueryAnswer, error) {
	q := strings.TrimSpace(paramString(req.Params, "sql"))
	// Fail closed on empty, multi-statement, commented or non-SELECT SQL.
	if q == "" || strings.Contains(q, ";") || strings.Contains(q, "--") || strings.Contains(q, "/*") || !selectOnlyRe.MatchString(q) || forbiddenSQLRe.MatchString(q) {
		return QueryAnswer{}, fmt.Errorf("%w: only single SELECT/WITH reads are allowed", ErrContextReadOnly)
	}
	if c.begin == nil {
		return QueryAnswer{}, fmt.Errorf("%w: pg connector not configured", ErrContextReadOnly)
	}
	tx, err := c.begin(ctx)
	if err != nil {
		return QueryAnswer{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// The DB layer enforces immutability, execution bounds and authority scoping.
	prefix := fmt.Sprintf("SET TRANSACTION READ ONLY; SET LOCAL statement_timeout = '%dms'; SET LOCAL app.authority_user = '%s';",
		c.spec.QueryTimeout.Milliseconds(), c.spec.AuthorityUserID)
	if err := tx.Exec(ctx, prefix); err != nil {
		return QueryAnswer{}, err
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return QueryAnswer{}, err
	}
	return QueryAnswer{ProviderID: c.spec.ID, Rows: rows[:min(len(rows), defaultMaxQueryRows)], Truncated: len(rows) > defaultMaxQueryRows}, nil
}

// WorkspaceTableReader returns up to limit records of one F21 table plus its allowed_principals (none when absent).
type WorkspaceTableReader func(ctx context.Context, workspaceID, slug string, limit int) ([]map[string]any, []string, error)

type WorkspaceTableConnector struct {
	connectorBase
	reader WorkspaceTableReader
}

func NewWorkspaceTableConnector(reader WorkspaceTableReader, spec ConnectorSpec) *WorkspaceTableConnector {
	return &WorkspaceTableConnector{connectorBase{spec}, reader}
}
func (c *WorkspaceTableConnector) Query(ctx context.Context, req QueryRequest) (QueryAnswer, error) {
	slug := paramString(req.Params, "table")
	if c.reader == nil || hasWriteIntent(req.Params) {
		return QueryAnswer{}, fmt.Errorf("%w: write intent or missing reader", ErrContextReadOnly)
	}
	if !validTableSlugRe.MatchString(slug) {
		return QueryAnswer{}, fmt.Errorf("%w: invalid table slug %q", ErrContextInvalidQuery, slug)
	}
	recs, allowed, err := c.reader(ctx, req.WorkspaceID, slug, defaultMaxQueryRows+1)
	if err != nil {
		return QueryAnswer{}, err
	}
	if !tableAllowedForPrincipal(req.PrincipalID, tableAccessPolicy{AllowedPrincipals: allowed}) {
		return QueryAnswer{}, fmt.Errorf("%w: principal %q lacks read access to table %q", ErrContextUnauthorized, req.PrincipalID, slug)
	}
	return QueryAnswer{ProviderID: c.spec.ID, Rows: recs[:min(len(recs), defaultMaxQueryRows)], Truncated: len(recs) > defaultMaxQueryRows}, nil
}

// HTTPGetConnector is a GET-only REST connector: OpenAPIGetConnector uses a path allowlist,
// GoogleWorkspaceReadConnector maps Drive/Sheets/Calendar services to OAuth-proxy paths.
type HTTPGetConnector struct {
	connectorBase
	baseURL      string
	do           func(*http.Request) (*http.Response, error)
	allowedPaths []string
	services     map[string]string
}
type OpenAPIGetConnector = HTTPGetConnector
type GoogleWorkspaceReadConnector = HTTPGetConnector

func NewOpenAPIGetConnector(spec ConnectorSpec, baseURL string, allowedPaths []string, client *http.Client) *OpenAPIGetConnector {
	if client == nil {
		client = http.DefaultClient
	}
	return &HTTPGetConnector{connectorBase{spec}, baseURL, client.Do, allowedPaths, nil}
}

var googleServices = map[string]string{
	"drive":    "/drive/v3/files",
	"sheets":   "/sheets/v4/spreadsheets/{id}/values/{range}",
	"calendar": "/calendar/v3/calendars/{id}/events",
}

func NewGoogleWorkspaceReadConnector(spec ConnectorSpec, proxyBaseURL string, client *http.Client) *GoogleWorkspaceReadConnector {
	if client == nil {
		client = http.DefaultClient
	}
	return &HTTPGetConnector{connectorBase{spec}, proxyBaseURL, client.Do, nil, googleServices}
}
func (c *HTTPGetConnector) Query(ctx context.Context, req QueryRequest) (QueryAnswer, error) {
	p := req.Params
	path, allowed := paramString(p, "path"), false
	if tmpl, ok := c.services[strings.ToLower(paramString(p, "service"))]; ok {
		path = strings.NewReplacer("{id}", url.PathEscape(paramString(p, "id")), "{range}", url.PathEscape(paramString(p, "range"))).Replace(tmpl)
		allowed = true
	}
	for _, prefix := range c.allowedPaths {
		allowed = allowed || prefix != "" && (path == prefix || strings.HasPrefix(path, strings.TrimRight(prefix, "/")+"/"))
	}
	if !allowed || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#") {
		return QueryAnswer{}, fmt.Errorf("%w: path %q is not allowed", ErrContextUnauthorized, path)
	}
	// Single HTTP exit: non-GET is rejected fail-closed; requests carry the usr_* authority and a deadline.
	if method := paramString(p, "method"); method != "" && !strings.EqualFold(method, http.MethodGet) {
		return QueryAnswer{}, fmt.Errorf("%w: method %q is not allowed", ErrContextReadOnly, method)
	}
	ctx, cancel := context.WithTimeout(ctx, c.spec.QueryTimeout)
	defer cancel()
	query := url.Values{}
	if raw, ok := p["query"].(map[string]any); ok {
		for k, v := range raw {
			query.Set(k, fmt.Sprint(v))
		}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.baseURL, "/")+path+"?"+query.Encode(), nil)
	if err != nil {
		return QueryAnswer{}, fmt.Errorf("%w: %v", ErrContextInvalidQuery, err)
	}
	httpReq.Header.Set(AuthorityUserHeader, c.spec.AuthorityUserID)
	resp, err := c.do(httpReq)
	if err != nil {
		if ctx.Err() == nil {
			return QueryAnswer{}, fmt.Errorf("%w: %s: %w", ErrContextInvalidQuery, c.spec.ID, err)
		}
		return QueryAnswer{}, fmt.Errorf("%w: %s exceeded %s", ErrContextTimeout, c.spec.ID, c.spec.QueryTimeout)
	}
	defer resp.Body.Close()
	var v any
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v) != nil {
		return QueryAnswer{}, fmt.Errorf("%w: %s returned HTTP %d or a non-JSON body", ErrContextInvalidQuery, c.spec.ID, resp.StatusCode)
	}
	rows := jsonToRows(v)
	return QueryAnswer{ProviderID: c.spec.ID, Rows: rows[:min(len(rows), defaultMaxQueryRows)], Truncated: len(rows) > defaultMaxQueryRows}, nil
}

// jsonToRows maps a JSON array, or the first array under a known envelope key, to rows.
func jsonToRows(v any) []map[string]any {
	arr, _ := v.([]any)
	if obj, ok := v.(map[string]any); ok {
		for _, k := range []string{"values", "items", "files", "records", "data", "rows"} {
			if a, ok := obj[k].([]any); ok {
				arr = a
				break
			}
		}
		if arr == nil {
			return []map[string]any{obj}
		}
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
