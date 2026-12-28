// Package router - F21 Workspace Business Systems HTTP routes (spec §5.2, §5.3, §6, §7).
//
// Mounted behind bearer auth + audit + workspace scope (R1, R33, R34). Every
// response uses an explicit allowlist DTO: secret values and secret_ref never
// leave the gateway. F21Deps is composed solely of narrow interfaces declared
// here so this lane compiles independently of internal/workspace/**.
package router

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// ---------------------------------------------------------------------------
// F21 dependency contract (minimal interfaces; lead wires core adapters later)
// ---------------------------------------------------------------------------

type F21OrgConnection struct {
	ID          string
	TenantID    string
	Provider    string
	DisplayName string
	AuthKind    string
	SecretRef   string // internal only; NEVER serialized to HTTP/MCP
	Status      string
	LastError   string
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type F21WorkspaceConnection struct {
	ID           string
	WorkspaceID  string
	ConnectionID string
	Alias        string
	Enabled      bool
	GrantedBy    string
	CreatedAt    time.Time
}

type F21Field struct {
	ID        string         `json:"id"`
	TableID   string         `json:"table_id"`
	Name      string         `json:"name"`
	FieldType string         `json:"field_type"`
	Config    map[string]any `json:"config"`
	Required  bool           `json:"required"`
}

// f21FieldTypes mirrors the CHECK on ws_fields.field_type (0023).
var f21FieldTypes = map[string]bool{"text": true, "number": true, "boolean": true, "date": true,
	"select": true, "link": true, "lookup": true, "rollup": true, "formula": true, "user": true,
	"auto_id": true, "file": true, "ai_autofill": true}

func f21ValidFields(fields []F21Field) bool {
	seen := map[string]bool{}
	for _, f := range fields {
		if f.Name == "" || seen[f.Name] || !f21FieldTypes[f.FieldType] {
			return false
		}
		seen[f.Name] = true
	}
	return true
}

type F21Table struct {
	ID            string
	WorkspaceID   string
	Slug          string
	DisplayName   string
	SchemaVersion int
	AccessPolicy  map[string]any
	Fields        []F21Field
	CreatedAt     time.Time
}

type F21Record struct {
	ID          string
	WorkspaceID string
	TableID     string
	Data        map[string]any
	Version     int
	CreatedBy   string
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type F21ImportResult struct {
	Imported  int
	Rejected  int
	RecordIDs []string
}

type F21SampleResult struct {
	FieldID   string
	Evaluated int
	Samples   []map[string]any
}

type F21Snapshot struct {
	ID          string
	WorkspaceID string
	Name        string
	Kind        string // manual|pre_agent_bulk|pre_restore_safety
	TableCount  int
	RecordCount int
	StorageKey  string // internal only; not serialized
	CreatedBy   string
	CreatedAt   time.Time
}

type F21RestoreResult struct {
	Preview          bool
	SnapshotID       string
	SafetySnapshotID string // mandatory when Preview == false
	TablesRestored   int
	RecordsRestored  int
	Diff             map[string]any
}

type F21CloneResult struct {
	WorkspaceID       string
	SourceWorkspaceID string
	CopyRecords       bool
	CopyHistory       bool
	AutomationStatus  string // must be "unpublished"
}

type F21OutboundWebhook struct {
	ID          string
	WorkspaceID string
	TargetURL   string
	EventTypes  []string
	SecretRef   string // internal only; NEVER serialized
	Enabled     bool
	CreatedBy   string
	CreatedAt   time.Time
}

type F21Scan struct {
	ID          string
	WorkspaceID string
	FactoryID   string
	RunID       string
	Status      string
	Counts      map[string]int
	StartedBy   string
	CreatedAt   time.Time
	CompletedAt time.Time
	Findings    []F21Finding
}

type F21Finding struct {
	ID            string
	ScanID        string
	WorkspaceID   string
	Severity      string
	RuleID        string
	Title         string
	Description   string
	FilePath      string
	LineNo        int
	Status        string
	FixWorkItemID string
	IgnoreReason  string
	UpdatedBy     string
	UpdatedAt     time.Time
}

type F21PreviewArtifact struct {
	ID          string
	WorkspaceID string
	CreatorID   string
	Scope       string // private|team|public
	Published   bool
	PublishedBy string
	TunnelID    string // must reference a pre-registered internal tunnel
}

type F21ProxyResponse struct {
	Status  int
	Headers map[string]string
	Body    []byte
}

// F21ConnectionStore is the 3-tier integration registry surface (F21-D3).
type F21ConnectionStore interface {
	ListOrgConnections(ctx context.Context) ([]F21OrgConnection, error)
	GetOrgConnection(ctx context.Context, connectionID string) (F21OrgConnection, error)
	CreateOrgConnection(ctx context.Context, in F21OrgConnection) (F21OrgConnection, error)
	ListWorkspaceConnections(ctx context.Context, workspaceID string) ([]F21WorkspaceConnection, error)
	BindWorkspaceConnection(ctx context.Context, in F21WorkspaceConnection) (F21WorkspaceConnection, error)
}

// F21DataStore is the workspace-scoped dynamic DB surface (F21-D1, F21-D8).
type F21DataStore interface {
	ListTables(ctx context.Context, workspaceID string) ([]F21Table, error)
	GetTable(ctx context.Context, workspaceID, slug string) (F21Table, error)
	CreateTable(ctx context.Context, in F21Table) (F21Table, error)
	ImportTable(ctx context.Context, workspaceID, slug, csv string, rows []map[string]any) (F21ImportResult, error)
	ListRecords(ctx context.Context, workspaceID, slug string, filter map[string]any, limit, offset int) ([]F21Record, error)
	CreateRecord(ctx context.Context, workspaceID, slug string, data map[string]any, principalID string) (F21Record, error)
	UpdateRecord(ctx context.Context, workspaceID, slug, recordID string, data map[string]any, principalID string) (F21Record, error)
	DeleteRecord(ctx context.Context, workspaceID, slug, recordID, principalID string) error
	TestSample(ctx context.Context, workspaceID, fieldID string, recordIDs []string, limit int) (F21SampleResult, error)
}

// F21BackupStore covers named snapshots, safety backups and safe clone (F21-D9).
type F21BackupStore interface {
	ListSnapshots(ctx context.Context, workspaceID string) ([]F21Snapshot, error)
	CreateSnapshot(ctx context.Context, in F21Snapshot) (F21Snapshot, error)
	RestoreSnapshot(ctx context.Context, workspaceID, snapshotID string, preview bool) (F21RestoreResult, error)
	CloneWorkspace(ctx context.Context, workspaceID, targetWorkspaceID string, copyRecords, copyHistory bool) (F21CloneResult, error)
}

// F21WebhookStore covers outbound webhook subscriptions (§5.4, §7).
type F21WebhookStore interface {
	ListWebhooks(ctx context.Context, workspaceID string) ([]F21OutboundWebhook, error)
	CreateWebhook(ctx context.Context, in F21OutboundWebhook) (F21OutboundWebhook, error)
	DeleteWebhook(ctx context.Context, workspaceID, webhookID string) error
}

// F21SecurityStore covers readonly scan findings and remediation (F21-D6, §5.2).
type F21SecurityStore interface {
	CreateScan(ctx context.Context, in F21Scan) (F21Scan, error)
	GetScan(ctx context.Context, workspaceID, scanID string) (F21Scan, error)
	FixFinding(ctx context.Context, workspaceID, findingID, principalID string) (F21Finding, error)
	IgnoreFinding(ctx context.Context, workspaceID, findingID, reason, principalID string) (F21Finding, error)
	ReopenFinding(ctx context.Context, workspaceID, findingID, principalID string) (F21Finding, error)
}

// F21PreviewProvider resolves artifacts and forwards only to registered tunnels (§5.3).
type F21PreviewProvider interface {
	GetArtifact(ctx context.Context, artID string) (F21PreviewArtifact, error)
	IsTunnelRegistered(ctx context.Context, tunnelID string) (bool, error)
	Proxy(ctx context.Context, tunnelID, reqPath, method string, headers map[string]string, body []byte) (F21ProxyResponse, error)
}

// F21Deps carries the narrow F21 subsystem interfaces. Nil fields degrade only
// their own endpoints to 503; no anonymous fallback routes are mounted.
type F21Deps struct {
	Connections F21ConnectionStore
	Data        F21DataStore
	Backups     F21BackupStore
	Webhooks    F21WebhookStore
	Security    F21SecurityStore
	Previews    F21PreviewProvider
	Ledger      audit.Ledger
	// AllowInsecureWebhooks is dev-only; production must keep it false so
	// non-HTTPS webhook targets are rejected with 422 ssrf_blocked (§7).
	AllowInsecureWebhooks bool
	LookupIP              func(context.Context, string) ([]net.IP, error)
	Now                   func() time.Time
}

// F21Backend is the aggregate contract a core implementation can satisfy so
// the lead can build F21Deps with F21DepsFromBackend.
type F21Backend interface {
	F21ConnectionStore
	F21DataStore
	F21BackupStore
	F21WebhookStore
	F21SecurityStore
	F21PreviewProvider
}

// F21DepsFromBackend adapts a single F21 core implementation into F21Deps.
func F21DepsFromBackend(b F21Backend) F21Deps {
	return F21Deps{
		Connections: b, Data: b, Backups: b, Webhooks: b,
		Security: b, Previews: b,
	}
}

// ---------------------------------------------------------------------------
// Route registration
// ---------------------------------------------------------------------------

// RegisterWorkspaceF21Routes mounts every F21 route from spec §6 behind
// auth.RequireBearerHandler + audit + workspace scope (R1, R33, R34).
func RegisterWorkspaceF21Routes(app *fiber.App, g fiber.Router, idp auth.IdentityProvider, ledger audit.Ledger, deps F21Deps) {
	if app == nil || idp == nil || g == nil {
		return
	}
	if ledger == nil {
		ledger = audit.NoopLedger{}
	}
	if deps.Ledger == nil {
		deps.Ledger = ledger
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.LookupIP == nil {
		deps.LookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
			return net.DefaultResolver.LookupIP(ctx, "ip", host)
		}
	}

	h := factoryHandler

	// 3-Tier Integration Registry.
	g.Get("/org/connections", h(func(c fiber.Ctx) error { return f21OrgConnectionList(c, deps) }))
	g.Post("/org/connections", h(func(c fiber.Ctx) error { return f21OrgConnectionCreate(c, deps) }))
	g.Get("/workspaces/:id/connections", h(func(c fiber.Ctx) error { return f21WorkspaceConnectionList(c, deps) }))
	g.Post("/workspaces/:id/connections", h(func(c fiber.Ctx) error { return f21WorkspaceConnectionBind(c, deps) }))

	// Dynamic DB.
	g.Get("/workspaces/:id/tables", h(func(c fiber.Ctx) error { return f21TableList(c, deps) }))
	g.Post("/workspaces/:id/tables", h(func(c fiber.Ctx) error { return f21TableCreate(c, deps) }))
	g.Post("/workspaces/:id/tables/:slug/import", h(func(c fiber.Ctx) error { return f21TableImport(c, deps) }))
	g.Get("/workspaces/:id/tables/:slug/records", h(func(c fiber.Ctx) error { return f21RecordList(c, deps) }))
	g.Post("/workspaces/:id/tables/:slug/records", h(func(c fiber.Ctx) error { return f21RecordCreate(c, deps) }))
	g.Patch("/workspaces/:id/tables/:slug/records", h(func(c fiber.Ctx) error { return f21RecordPatch(c, deps) }))
	g.Delete("/workspaces/:id/tables/:slug/records", h(func(c fiber.Ctx) error { return f21RecordDelete(c, deps) }))
	g.Post("/workspaces/:id/fields/:fid/test-sample", h(func(c fiber.Ctx) error { return f21FieldTestSample(c, deps) }))

	// Named DB Backups & Safe Clone.
	g.Get("/workspaces/:id/db-snapshots", h(func(c fiber.Ctx) error { return f21SnapshotList(c, deps) }))
	g.Post("/workspaces/:id/db-snapshots", h(func(c fiber.Ctx) error { return f21SnapshotCreate(c, deps) }))
	g.Post("/workspaces/:id/db-snapshots/:sid/restore", h(func(c fiber.Ctx) error { return f21SnapshotRestore(c, deps) }))
	g.Post("/workspaces/:id/clone", h(func(c fiber.Ctx) error { return f21WorkspaceClone(c, deps) }))

	// Outbound Webhooks (SSRF guarded).
	g.Get("/workspaces/:id/outbound-webhooks", h(func(c fiber.Ctx) error { return f21WebhookList(c, deps) }))
	g.Post("/workspaces/:id/outbound-webhooks", h(func(c fiber.Ctx) error { return f21WebhookCreate(c, deps) }))
	g.Delete("/workspaces/:id/outbound-webhooks", h(func(c fiber.Ctx) error { return f21WebhookDelete(c, deps) }))

	// Security Scans & Remediation.
	g.Post("/workspaces/:id/security-scans", h(func(c fiber.Ctx) error { return f21ScanCreate(c, deps) }))
	g.Get("/workspaces/:id/security-scans/:scan_id", h(func(c fiber.Ctx) error { return f21ScanGet(c, deps) }))
	g.Post("/workspaces/:id/findings/:fid/fix", h(func(c fiber.Ctx) error { return f21FindingAction(c, deps, "fix") }))
	g.Post("/workspaces/:id/findings/:fid/ignore", h(func(c fiber.Ctx) error { return f21FindingAction(c, deps, "ignore") }))
	g.Post("/workspaces/:id/findings/:fid/reopen", h(func(c fiber.Ctx) error { return f21FindingAction(c, deps, "reopen") }))

	// App Preview & Publish Proxy (§5.3 + F20.1 short-lived ticket auth).
	g.Post("/previews/:art_id/ticket", h(func(c fiber.Ctx) error { return f21IssuePreviewTicket(c, deps) }))
	g.Delete("/previews/tickets/:jti", h(func(c fiber.Ctx) error { return f21RevokePreviewTicket(c, deps) }))
	p := app.Group("/preview", previewTicketOrBearerMiddleware(idp, deps.Now), audit.RecordMiddlewareFor(ledger, authorityChain))
	p.Get("/:art_id", h(func(c fiber.Ctx) error { return f21PreviewProxy(c, deps) }))
	p.Get("/:art_id/*", h(func(c fiber.Ctx) error { return f21PreviewProxy(c, deps) }))
}

func f21Err(status int, code string) error {
	return factoryHTTPError{status: status, code: code}
}

func f21JSON(c fiber.Ctx, dst any) error {
	if len(c.Body()) == 0 {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	if err := json.Unmarshal(c.Body(), dst); err != nil {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	return nil
}

func f21Scope(c fiber.Ctx, p auth.Principal, wsID string) error {
	if wsID == "" || !p.HasWorkspaceAccess(wsID) {
		return f21Err(http.StatusNotFound, "not_found")
	}
	c.Locals("audit.workspace_id", wsID)
	return nil
}

func f21Principal(c fiber.Ctx) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(c)
	if !ok || p.ID == "" {
		return auth.Principal{}, f21Err(http.StatusUnauthorized, "unauthorized")
	}
	return p, nil
}

func f21IsAdmin(p auth.Principal) bool { return f20IsAdmin(p) }

func f21Limit(raw string, def, max int) int {
	if raw == "" {
		return def
	}
	n := f20Limit(raw, max)
	return n
}

// ---------------------------------------------------------------------------
// Allowlist DTOs — never include secret values or secret_ref.
// ---------------------------------------------------------------------------

func f21OrgConnDTO(in F21OrgConnection) fiber.Map {
	return fiber.Map{
		"id": in.ID, "tenant_id": in.TenantID, "provider": in.Provider,
		"display_name": in.DisplayName, "auth_kind": in.AuthKind,
		"status": in.Status, "last_error": in.LastError,
		"created_by": in.CreatedBy, "created_at": in.CreatedAt, "updated_at": in.UpdatedAt,
	}
}

func f21WorkspaceConnDTO(in F21WorkspaceConnection) fiber.Map {
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "connection_id": in.ConnectionID,
		"alias": in.Alias, "enabled": in.Enabled,
		"granted_by": in.GrantedBy, "created_at": in.CreatedAt,
	}
}

func f21FieldDTO(in F21Field) fiber.Map {
	return fiber.Map{
		"id": in.ID, "table_id": in.TableID, "name": in.Name,
		"field_type": in.FieldType, "config": in.Config, "required": in.Required,
	}
}

func f21TableDTO(in F21Table) fiber.Map {
	fields := make([]fiber.Map, 0, len(in.Fields))
	for _, f := range in.Fields {
		fields = append(fields, f21FieldDTO(f))
	}
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "slug": in.Slug,
		"display_name": in.DisplayName, "schema_version": in.SchemaVersion,
		"access_policy": in.AccessPolicy, "fields": fields, "created_at": in.CreatedAt,
	}
}

func f21RecordDTO(in F21Record) fiber.Map {
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "table_id": in.TableID,
		"data": in.Data, "version": in.Version,
		"created_by": in.CreatedBy, "updated_by": in.UpdatedBy,
		"created_at": in.CreatedAt, "updated_at": in.UpdatedAt,
	}
}

func f21SnapshotDTO(in F21Snapshot) fiber.Map {
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "name": in.Name,
		"kind": in.Kind, "table_count": in.TableCount, "record_count": in.RecordCount,
		"created_by": in.CreatedBy, "created_at": in.CreatedAt,
	}
}

func f21WebhookDTO(in F21OutboundWebhook) fiber.Map {
	events := in.EventTypes
	if events == nil {
		events = []string{}
	}
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "target_url": in.TargetURL,
		"event_types": events, "enabled": in.Enabled,
		"created_by": in.CreatedBy, "created_at": in.CreatedAt,
	}
}

func f21FindingDTO(in F21Finding) fiber.Map {
	return fiber.Map{
		"id": in.ID, "scan_id": in.ScanID, "workspace_id": in.WorkspaceID,
		"severity": in.Severity, "rule_id": in.RuleID, "title": in.Title,
		"description": in.Description, "file_path": in.FilePath, "line_no": in.LineNo,
		"status": in.Status, "fix_work_item_id": in.FixWorkItemID,
		"ignore_reason": in.IgnoreReason, "updated_by": in.UpdatedBy, "updated_at": in.UpdatedAt,
	}
}

func f21ScanDTO(in F21Scan) fiber.Map {
	counts := in.Counts
	if counts == nil {
		counts = map[string]int{}
	}
	return fiber.Map{
		"id": in.ID, "workspace_id": in.WorkspaceID, "factory_id": in.FactoryID,
		"run_id": in.RunID, "status": in.Status, "counts": counts,
		"started_by": in.StartedBy, "created_at": in.CreatedAt, "completed_at": in.CompletedAt,
	}
}

func f21Audit(deps F21Deps, c fiber.Ctx, p auth.Principal, wsID, action, outcome, taskID string) {
	if deps.Ledger == nil {
		return
	}
	_, _ = deps.Ledger.Append(c.Context(), audit.Event{
		WorkspaceID: wsID, PrincipalID: p.ID, Action: action,
		Outcome: outcome, TaskID: taskID,
	})
}

// ---------------------------------------------------------------------------
// 3-Tier Integrations
// ---------------------------------------------------------------------------

func f21OrgConnectionList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	if !f21IsAdmin(p) {
		return f21Err(http.StatusForbidden, "admin_required")
	}
	if deps.Connections == nil {
		return f21Err(http.StatusServiceUnavailable, "connections_unavailable")
	}
	rows, err := deps.Connections.ListOrgConnections(c.Context())
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "connection_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		items = append(items, f21OrgConnDTO(r))
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21OrgConnectionCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	if !f21IsAdmin(p) {
		return f21Err(http.StatusForbidden, "admin_required")
	}
	if deps.Connections == nil {
		return f21Err(http.StatusServiceUnavailable, "connections_unavailable")
	}
	var req struct {
		Provider    string `json:"provider"`
		DisplayName string `json:"display_name"`
		AuthKind    string `json:"auth_kind"`
		SecretRef   string `json:"secret_ref"`
		TenantID    string `json:"tenant_id"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if req.Provider == "" || req.DisplayName == "" || req.SecretRef == "" {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	switch req.AuthKind {
	case "oauth2", "api_key", "webhook_secret", "app_install":
	default:
		return f21Err(http.StatusUnprocessableEntity, "invalid_auth_kind")
	}
	now := deps.Now().UTC()
	in := F21OrgConnection{
		TenantID: req.TenantID, Provider: req.Provider, DisplayName: req.DisplayName,
		AuthKind: req.AuthKind, SecretRef: req.SecretRef, Status: "active",
		CreatedBy: p.ID, CreatedAt: now, UpdatedAt: now,
	}
	row, err := deps.Connections.CreateOrgConnection(c.Context(), in)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "connection_store_error"})
	}
	f21Audit(deps, c, p, "", "org.connection.created", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"connection": f21OrgConnDTO(row)})
}

func f21WorkspaceConnectionList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Connections == nil {
		return f21Err(http.StatusServiceUnavailable, "connections_unavailable")
	}
	rows, err := deps.Connections.ListWorkspaceConnections(c.Context(), wsID)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "connection_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		if r.WorkspaceID != wsID {
			continue // defense in depth against a leaky core store
		}
		items = append(items, f21WorkspaceConnDTO(r))
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21WorkspaceConnectionBind(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	// Only org admins may grant an org connection to a workspace (Z3, R33).
	if !f21IsAdmin(p) {
		return f21Err(http.StatusForbidden, "admin_required")
	}
	if deps.Connections == nil {
		return f21Err(http.StatusServiceUnavailable, "connections_unavailable")
	}
	var req struct {
		WorkspaceID  string `json:"workspace_id"`
		ConnectionID string `json:"connection_id"`
		Alias        string `json:"alias"`
		Enabled      *bool  `json:"enabled"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if req.WorkspaceID != "" && req.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "not_found")
	}
	if req.ConnectionID == "" || req.Alias == "" {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	orgConn, err := deps.Connections.GetOrgConnection(c.Context(), req.ConnectionID)
	if err != nil || orgConn.ID == "" {
		return f21Err(http.StatusNotFound, "connection_not_found")
	}
	if orgConn.Status != "active" {
		return f21Err(http.StatusUnprocessableEntity, "connection_inactive")
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	row, err := deps.Connections.BindWorkspaceConnection(c.Context(), F21WorkspaceConnection{
		WorkspaceID: wsID, ConnectionID: req.ConnectionID, Alias: req.Alias,
		Enabled: enabled, GrantedBy: p.ID, CreatedAt: deps.Now().UTC(),
	})
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "not_found")
	}
	f21Audit(deps, c, p, wsID, "workspace.connection.bound", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"connection": f21WorkspaceConnDTO(row)})
}

// ---------------------------------------------------------------------------
// Dynamic DB: tables, import, records, AI field test-sample
// ---------------------------------------------------------------------------

var f21SlugRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func f21DataTable(c fiber.Ctx, deps F21Deps, wsID, slug string) (F21Table, error) {
	if deps.Data == nil {
		return F21Table{}, f21Err(http.StatusServiceUnavailable, "data_unavailable")
	}
	if slug == "" || !f21SlugRe.MatchString(slug) {
		return F21Table{}, f21Err(http.StatusNotFound, "table_not_found")
	}
	t, err := deps.Data.GetTable(c.Context(), wsID, slug)
	if err != nil || t.WorkspaceID != wsID || t.Slug != slug {
		return F21Table{}, f21Err(http.StatusNotFound, "table_not_found")
	}
	return t, nil
}

func f21TableList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Data == nil {
		return f21Err(http.StatusServiceUnavailable, "data_unavailable")
	}
	rows, err := deps.Data.ListTables(c.Context(), wsID)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "data_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		if r.WorkspaceID == wsID {
			items = append(items, f21TableDTO(r))
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21TableCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Data == nil {
		return f21Err(http.StatusServiceUnavailable, "data_unavailable")
	}
	var req struct {
		Slug         string         `json:"slug"`
		DisplayName  string         `json:"display_name"`
		AccessPolicy map[string]any `json:"access_policy"`
		Fields       []F21Field     `json:"fields"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if !f21SlugRe.MatchString(req.Slug) {
		return f21Err(http.StatusUnprocessableEntity, "invalid_slug")
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Slug
	}
	if !f21ValidFields(req.Fields) {
		return f21Err(http.StatusUnprocessableEntity, "invalid_field")
	}
	in := F21Table{
		WorkspaceID: wsID, Slug: req.Slug, DisplayName: req.DisplayName,
		SchemaVersion: 1, AccessPolicy: req.AccessPolicy, Fields: req.Fields,
		CreatedAt: deps.Now().UTC(),
	}
	row, err := deps.Data.CreateTable(c.Context(), in)
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusConflict, "table_create_failed")
	}
	f21Audit(deps, c, p, wsID, "ws.table.created", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"table": f21TableDTO(row)})
}

func f21TableImport(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, err := f21DataTable(c, deps, wsID, slug); err != nil {
		return err
	}
	var req struct {
		CSV  string           `json:"csv"`
		Rows []map[string]any `json:"rows"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if strings.TrimSpace(req.CSV) == "" && len(req.Rows) == 0 {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	if len(req.Rows) > 10000 {
		return f21Err(http.StatusRequestEntityTooLarge, "too_many_rows")
	}
	res, err := deps.Data.ImportTable(c.Context(), wsID, slug, req.CSV, req.Rows)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "import_failed"})
	}
	f21Audit(deps, c, p, wsID, "ws.table.imported", "ok", slug)
	return c.JSON(fiber.Map{
		"imported": res.Imported, "rejected": res.Rejected, "record_ids": res.RecordIDs,
	})
}

func f21RecordList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, err := f21DataTable(c, deps, wsID, slug); err != nil {
		return err
	}
	filter := map[string]any{}
	if raw := c.Query("filter"); raw != "" {
		if json.Unmarshal([]byte(raw), &filter) != nil {
			return f21Err(http.StatusBadRequest, "invalid_filter")
		}
	}
	limit := f21Limit(c.Query("limit"), 50, 200)
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		if n := f20Limit(raw, 100000); n > 0 {
			offset = n
		}
	}
	rows, err := deps.Data.ListRecords(c.Context(), wsID, slug, filter, limit, offset)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "data_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		if r.WorkspaceID == wsID {
			items = append(items, f21RecordDTO(r))
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21RecordCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, err := f21DataTable(c, deps, wsID, slug); err != nil {
		return err
	}
	var req struct {
		Data map[string]any `json:"data"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if len(req.Data) == 0 {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	row, err := deps.Data.CreateRecord(c.Context(), wsID, slug, req.Data, p.ID)
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "table_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.record.created", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"record": f21RecordDTO(row)})
}

func f21RecordID(c fiber.Ctx) string {
	id := c.Query("record_id")
	if id == "" {
		var req struct {
			RecordID string `json:"record_id"`
			ID       string `json:"id"`
		}
		_ = json.Unmarshal(c.Body(), &req)
		if req.RecordID != "" {
			return req.RecordID
		}
		return req.ID
	}
	return id
}

func f21RecordPatch(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, err := f21DataTable(c, deps, wsID, slug); err != nil {
		return err
	}
	var req struct {
		Data map[string]any `json:"data"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	recID := f21RecordID(c)
	if recID == "" {
		return f21Err(http.StatusBadRequest, "record_id_required")
	}
	if len(req.Data) == 0 {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	row, err := deps.Data.UpdateRecord(c.Context(), wsID, slug, recID, req.Data, p.ID)
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "record_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.record.updated", "ok", row.ID)
	return c.JSON(fiber.Map{"record": f21RecordDTO(row)})
}

func f21RecordDelete(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, err := f21DataTable(c, deps, wsID, slug); err != nil {
		return err
	}
	recID := f21RecordID(c)
	if recID == "" {
		return f21Err(http.StatusBadRequest, "record_id_required")
	}
	if err := deps.Data.DeleteRecord(c.Context(), wsID, slug, recID, p.ID); err != nil {
		return f21Err(http.StatusNotFound, "record_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.record.deleted", "ok", recID)
	return c.JSON(fiber.Map{"deleted": true})
}

func f21FieldTestSample(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	fid := c.Params("fid")
	if fid == "" {
		return f21Err(http.StatusNotFound, "field_not_found")
	}
	if deps.Data == nil {
		return f21Err(http.StatusServiceUnavailable, "data_unavailable")
	}
	var req struct {
		RecordIDs []string `json:"record_ids"`
		Limit     int      `json:"limit"`
	}
	if len(c.Body()) > 0 {
		if err := f21JSON(c, &req); err != nil {
			return err
		}
	}
	// Test-on-Sample is capped at 5 records (F21-D8, §6).
	if len(req.RecordIDs) > 5 || req.Limit > 5 {
		return f21Err(http.StatusUnprocessableEntity, "sample_limit_exceeded")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	res, err := deps.Data.TestSample(c.Context(), wsID, fid, req.RecordIDs, limit)
	if err != nil {
		return f21Err(http.StatusNotFound, "field_not_found")
	}
	evaluated := res.Evaluated
	if evaluated > 5 {
		evaluated = 5
	}
	samples := res.Samples
	if len(samples) > 5 {
		samples = samples[:5]
	}
	f21Audit(deps, c, p, wsID, "ws.field.test_sample", "ok", fid)
	return c.JSON(fiber.Map{
		"field_id": fid, "evaluated": evaluated, "samples": samples,
	})
}

// ---------------------------------------------------------------------------
// Named DB Backups, Safe Restore & Clone (F21-D9)
// ---------------------------------------------------------------------------

func f21SnapshotList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Backups == nil {
		return f21Err(http.StatusServiceUnavailable, "backups_unavailable")
	}
	rows, err := deps.Backups.ListSnapshots(c.Context(), wsID)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "backup_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		if r.WorkspaceID == wsID {
			items = append(items, f21SnapshotDTO(r))
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21SnapshotCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Backups == nil {
		return f21Err(http.StatusServiceUnavailable, "backups_unavailable")
	}
	var req struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if strings.TrimSpace(req.Name) == "" {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	if req.Kind == "" {
		req.Kind = "manual"
	}
	switch req.Kind {
	case "manual", "pre_agent_bulk", "pre_restore_safety":
	default:
		return f21Err(http.StatusUnprocessableEntity, "invalid_snapshot_kind")
	}
	row, err := deps.Backups.CreateSnapshot(c.Context(), F21Snapshot{
		WorkspaceID: wsID, Name: req.Name, Kind: req.Kind,
		CreatedBy: p.ID, CreatedAt: deps.Now().UTC(),
	})
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "workspace_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.snapshot.created", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"snapshot": f21SnapshotDTO(row)})
}

func f21SnapshotRestore(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	sid := c.Params("sid")
	if sid == "" {
		return f21Err(http.StatusNotFound, "snapshot_not_found")
	}
	if deps.Backups == nil {
		return f21Err(http.StatusServiceUnavailable, "backups_unavailable")
	}
	var req struct {
		Preview bool `json:"preview"`
	}
	if len(c.Body()) > 0 {
		if err := f21JSON(c, &req); err != nil {
			return err
		}
	}
	res, err := deps.Backups.RestoreSnapshot(c.Context(), wsID, sid, req.Preview)
	if err != nil {
		return f21Err(http.StatusNotFound, "snapshot_not_found")
	}
	// Restore never overwrites data without a pre_restore_safety snapshot.
	if !req.Preview && res.SafetySnapshotID == "" {
		return f21Err(http.StatusInternalServerError, "safety_snapshot_missing")
	}
	if !req.Preview {
		f21Audit(deps, c, p, wsID, "ws.snapshot.restored", "ok", sid)
	}
	return c.JSON(fiber.Map{
		"preview": res.Preview, "snapshot_id": sid,
		"safety_snapshot_id": res.SafetySnapshotID,
		"tables_restored":    res.TablesRestored, "records_restored": res.RecordsRestored,
		"diff": res.Diff,
	})
}

func f21WorkspaceClone(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Backups == nil {
		return f21Err(http.StatusServiceUnavailable, "backups_unavailable")
	}
	var req struct {
		TargetWorkspaceID string `json:"target_workspace_id"`
		CopyRecords       bool   `json:"copy_records"`
		CopyHistory       bool   `json:"copy_history"`
	}
	if len(c.Body()) > 0 {
		if err := f21JSON(c, &req); err != nil {
			return err
		}
	}
	if req.TargetWorkspaceID != "" && !p.HasWorkspaceAccess(req.TargetWorkspaceID) {
		return f21Err(http.StatusNotFound, "not_found")
	}
	res, err := deps.Backups.CloneWorkspace(c.Context(), wsID, req.TargetWorkspaceID, req.CopyRecords, req.CopyHistory)
	if err != nil {
		return f21Err(http.StatusNotFound, "workspace_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.workspace.cloned", "ok", res.WorkspaceID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"workspace_id": res.WorkspaceID, "source_workspace_id": wsID,
		"copy_records": req.CopyRecords, "copy_history": req.CopyHistory,
		"automation_status": "unpublished", // F19 D19.12 / F21 §4: always unpublished in clone
	})
}

// ---------------------------------------------------------------------------
// Outbound Webhooks & SSRF guard (§7: 422 ssrf_blocked)
// ---------------------------------------------------------------------------

func f21IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 10 || v4[0] == 127 || v4[0] == 0 || v4[0] >= 224 {
			return true
		}
		if v4[0] == 169 && v4[1] == 254 {
			return true
		}
		if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
			return true
		}
		if v4[0] == 192 && v4[1] == 168 {
			return true
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 { // CGNAT 100.64.0.0/10
			return true
		}
		return false
	}
	low := strings.ToLower(ip.String())
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
		strings.HasPrefix(low, "fc") || strings.HasPrefix(low, "fd")
}

func f21ValidateWebhookURL(ctx context.Context, deps F21Deps, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") {
		return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
	}
	if u.Scheme != "https" {
		if !(deps.AllowInsecureWebhooks && u.Scheme == "http" && f21IsLoopbackHost(host)) {
			return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		if f21IsBlockedIP(ip) {
			return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
		}
		return raw, nil
	}
	ips, err := deps.LookupIP(ctx, host)
	if err != nil || len(ips) == 0 {
		return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
	}
	for _, ip := range ips {
		if f21IsBlockedIP(ip) {
			return "", f21Err(http.StatusUnprocessableEntity, "ssrf_blocked")
		}
	}
	return raw, nil
}

func f21IsLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func f21WebhookList(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Webhooks == nil {
		return f21Err(http.StatusServiceUnavailable, "webhooks_unavailable")
	}
	rows, err := deps.Webhooks.ListWebhooks(c.Context(), wsID)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "webhook_store_error"})
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		if r.WorkspaceID == wsID {
			items = append(items, f21WebhookDTO(r))
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

func f21WebhookCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Webhooks == nil {
		return f21Err(http.StatusServiceUnavailable, "webhooks_unavailable")
	}
	var req struct {
		TargetURL  string   `json:"target_url"`
		EventTypes []string `json:"event_types"`
		SecretRef  string   `json:"secret_ref"`
		Enabled    *bool    `json:"enabled"`
	}
	if err := f21JSON(c, &req); err != nil {
		return err
	}
	if _, err := f21ValidateWebhookURL(c.Context(), deps, req.TargetURL); err != nil {
		return err
	}
	if len(req.EventTypes) == 0 {
		return f21Err(http.StatusBadRequest, "invalid_request")
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	row, err := deps.Webhooks.CreateWebhook(c.Context(), F21OutboundWebhook{
		WorkspaceID: wsID, TargetURL: req.TargetURL, EventTypes: req.EventTypes,
		SecretRef: req.SecretRef, Enabled: enabled,
		CreatedBy: p.ID, CreatedAt: deps.Now().UTC(),
	})
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.outbound_webhook.created", "ok", row.ID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"webhook": f21WebhookDTO(row)})
}

func f21WebhookDelete(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Webhooks == nil {
		return f21Err(http.StatusServiceUnavailable, "webhooks_unavailable")
	}
	id := c.Query("id")
	if id == "" {
		var req struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(c.Body(), &req)
		id = req.ID
	}
	if id == "" {
		return f21Err(http.StatusBadRequest, "webhook_id_required")
	}
	if err := deps.Webhooks.DeleteWebhook(c.Context(), wsID, id); err != nil {
		return f21Err(http.StatusNotFound, "webhook_not_found")
	}
	f21Audit(deps, c, p, wsID, "ws.outbound_webhook.deleted", "ok", id)
	return c.JSON(fiber.Map{"deleted": true})
}

// ---------------------------------------------------------------------------
// Security Scans & Findings (F21-D6, §5.2, §7)
// ---------------------------------------------------------------------------

func f21ScanCreate(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Security == nil {
		return f21Err(http.StatusServiceUnavailable, "security_unavailable")
	}
	var req struct {
		FactoryID string `json:"factory_id"`
	}
	if len(c.Body()) > 0 {
		if err := f21JSON(c, &req); err != nil {
			return err
		}
	}
	row, err := deps.Security.CreateScan(c.Context(), F21Scan{
		WorkspaceID: wsID, FactoryID: req.FactoryID, Status: "queued",
		StartedBy: p.ID, CreatedAt: deps.Now().UTC(),
	})
	if err != nil || row.WorkspaceID != wsID {
		return f21Err(http.StatusNotFound, "workspace_not_found")
	}
	f21Audit(deps, c, p, wsID, "security.scan.started", "ok", row.ID)
	return c.Status(http.StatusAccepted).JSON(fiber.Map{"scan": f21ScanDTO(row)})
}

func f21ScanGet(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Security == nil {
		return f21Err(http.StatusServiceUnavailable, "security_unavailable")
	}
	scanID := c.Params("scan_id")
	row, err := deps.Security.GetScan(c.Context(), wsID, scanID)
	if err != nil || row.WorkspaceID != wsID || row.ID != scanID {
		return f21Err(http.StatusNotFound, "scan_not_found")
	}
	findings := make([]fiber.Map, 0, len(row.Findings))
	for _, f := range row.Findings {
		if f.WorkspaceID == wsID {
			findings = append(findings, f21FindingDTO(f))
		}
	}
	return c.JSON(fiber.Map{"scan": f21ScanDTO(row), "findings": findings})
}

func f21FindingAction(c fiber.Ctx, deps F21Deps, action string) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	wsID := c.Params("id")
	if err := f21Scope(c, p, wsID); err != nil {
		return err
	}
	if deps.Security == nil {
		return f21Err(http.StatusServiceUnavailable, "security_unavailable")
	}
	fid := c.Params("fid")
	if fid == "" {
		return f21Err(http.StatusNotFound, "finding_not_found")
	}
	var finding F21Finding
	switch action {
	case "fix":
		finding, err = deps.Security.FixFinding(c.Context(), wsID, fid, p.ID)
	case "ignore":
		var req struct {
			Reason string `json:"reason"`
		}
		if err := f21JSON(c, &req); err != nil {
			return err
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			return f21Err(http.StatusBadRequest, "reason_required")
		}
		finding, err = deps.Security.IgnoreFinding(c.Context(), wsID, fid, reason, p.ID)
		if err == nil {
			f21Audit(deps, c, p, wsID, "security.finding.ignored", "ok", fid)
		}
	case "reopen":
		finding, err = deps.Security.ReopenFinding(c.Context(), wsID, fid, p.ID)
		if err == nil {
			f21Audit(deps, c, p, wsID, "security.finding.reopened", "ok", fid)
		}
	default:
		return f21Err(http.StatusNotFound, "not_found")
	}
	if err != nil || finding.WorkspaceID != wsID || finding.ID != fid {
		return f21Err(http.StatusNotFound, "finding_not_found")
	}
	if action == "fix" {
		f21Audit(deps, c, p, wsID, "security.finding.fix_requested", "ok", fid)
	}
	return c.JSON(fiber.Map{"finding": f21FindingDTO(finding)})
}

// ---------------------------------------------------------------------------
// App Preview & Publish Proxy (§5.3) — only pre-registered tunnels
// ---------------------------------------------------------------------------

var f21ForwardHeaders = []string{"Accept", "Accept-Language", "Range", "Content-Type"}
var f21HopHeaders = map[string]bool{
	"connection": true, "keep-alive": true, "proxy-authenticate": true,
	"proxy-authorization": true, "te": true, "trailers": true,
	"transfer-encoding": true, "upgrade": true, "content-length": true,
}

func f21PreviewProxy(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	if deps.Previews == nil {
		return f21Err(http.StatusServiceUnavailable, "preview_unavailable")
	}
	artID := c.Params("art_id")
	art, err := deps.Previews.GetArtifact(c.Context(), artID)
	if err != nil || art.ID == "" || art.ID != artID {
		return f21Err(http.StatusNotFound, "artifact_not_found")
	}
	c.Locals("audit.workspace_id", art.WorkspaceID)

	// scope: private = creator/admin, team = workspace member,
	// public = only when explicitly published by an admin.
	switch art.Scope {
	case "private":
		if p.ID != art.CreatorID && !f21IsAdmin(p) {
			return f21Err(http.StatusForbidden, "forbidden")
		}
	case "team":
		if !p.HasWorkspaceAccess(art.WorkspaceID) {
			return f21Err(http.StatusNotFound, "not_found")
		}
	case "public":
		if !art.Published {
			return f21Err(http.StatusForbidden, "forbidden")
		}
	default:
		return f21Err(http.StatusForbidden, "forbidden")
	}
	if art.TunnelID == "" {
		return f21Err(http.StatusNotFound, "tunnel_not_found")
	}
	ok, err := deps.Previews.IsTunnelRegistered(c.Context(), art.TunnelID)
	if err != nil || !ok {
		return f21Err(http.StatusNotFound, "tunnel_not_found")
	}
	rawPath := c.Params("*")
	if strings.Contains(rawPath, "..") || strings.Contains(rawPath, "\\") {
		return f21Err(http.StatusBadRequest, "invalid_path")
	}
	reqPath := path.Clean("/" + rawPath)
	headers := map[string]string{}
	for _, key := range f21ForwardHeaders {
		if v := c.Get(key); v != "" {
			headers[key] = v
		}
	}
	// Never forward the gateway bearer token to a preview upstream.
	var body []byte
	if c.Method() == http.MethodPost || c.Method() == http.MethodPut || c.Method() == http.MethodPatch {
		body = c.Body()
	}
	res, err := deps.Previews.Proxy(c.Context(), art.TunnelID, reqPath, c.Method(), headers, body)
	if err != nil {
		return f21Err(http.StatusBadGateway, "preview_upstream_error")
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cache-Control", "private, no-store")
	c.Set("Content-Security-Policy", "frame-ancestors 'self'")
	c.Set("Referrer-Policy", "no-referrer")
	for k, v := range res.Headers {
		low := strings.ToLower(k)
		if f21HopHeaders[low] || low == "content-type" || low == "x-content-type-options" || low == "cache-control" {
			continue
		}
		c.Set(k, v)
	}
	status := res.Status
	if status <= 0 {
		status = http.StatusOK
	}
	if ct := res.Headers["Content-Type"]; ct != "" {
		c.Set("Content-Type", ct)
	}
	return c.Status(status).Send(res.Body)
}
