// Package routeadapter adapts the F21 core packages to the narrow
// router.F21Backend contract used by the gateway HTTP/MCP surface.
package routeadapter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace"
	"github.com/aegis/aegis/internal/workspace/backups"
	"github.com/aegis/aegis/internal/workspace/connections"
	"github.com/aegis/aegis/internal/workspace/data"
	"github.com/aegis/aegis/internal/workspace/preview"
	"github.com/aegis/aegis/internal/workspace/security"
	"github.com/aegis/aegis/internal/workspace/webhooks"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrUnavailable = errors.New("f21 backend unavailable")

const maxProxyResponseBytes = 32 << 20 // 32 MiB upper bound on upstream preview body

// Backend holds the Postgres-backed F21 core stores and services.
type Backend struct {
	pool          *pgxpool.Pool
	Connections   connections.Store
	Data          data.Store
	DataSvc       *data.Service
	Backups       *backups.Service
	SnapshotStore backups.SnapshotStore
	SecurityStore security.Store
	Webhooks      webhooks.Store
	SecuritySvc   *security.Service
	Preview       preview.Store
	Guard         *webhooks.Guard
	Now           func() time.Time

	proxyClientOnce sync.Once
	proxyClient     *http.Client
}

func (b *Backend) proxyHTTPClient() *http.Client {
	b.proxyClientOnce.Do(func() {
		g := b.Guard
		if g == nil {
			g = &webhooks.Guard{}
		}
		tr := g.SafeTransport()
		tr.MaxIdleConns = 64
		tr.MaxIdleConnsPerHost = 16
		tr.IdleConnTimeout = 60 * time.Second
		b.proxyClient = &http.Client{
			Transport: tr,
			Timeout:   15 * time.Second,
		}
	})
	return b.proxyClient
}

// New builds the Postgres-backed F21 adapter. attachSecurity must be called
// once workitem.Service and the audit ledger are available.
func New(pool *pgxpool.Pool) *Backend {
	if pool == nil {
		return nil
	}
	b := &Backend{
		pool:        pool,
		Connections: connections.NewPostgresStore(pool),
		Data:        data.NewPostgresStore(pool),
		Webhooks:    webhooks.NewPostgresStore(pool),
		Preview:     preview.NewPostgresStore(pool),
		Guard:       &webhooks.Guard{},
		Now:         time.Now,
	}
	b.DataSvc = &data.Service{Store: b.Data, Now: b.Now}
	b.SnapshotStore = backups.NewPostgresSnapshotStore(pool)
	b.SecurityStore = security.NewPostgresStore(pool)
	b.Backups = &backups.Service{
		Data:        &coreDataAdapter{store: b.Data},
		Snapshots:   b.SnapshotStore,
		Blobs:       backups.NewFSBlobStore(""),
		Automations: &pgAutomationCloner{pool: pool},
		Now:         b.Now,
	}
	return b
}

// AttachSecurity binds the F16 work item creator + audit ledger to the scan service.
func (b *Backend) AttachSecurity(cfg security.Config) {
	if b != nil {
		b.SecuritySvc = security.NewService(cfg)
	}
}

func (b *Backend) clock() time.Time {
	if b != nil && b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func principalFor(ws, id string) auth.Principal {
	if id == "" {
		id = "usr_workspace"
	}
	return auth.Principal{
		ID:         id,
		Kind:       auth.KindHuman,
		Workspaces: []string{ws},
		Flags:      []string{"workspace_member"},
	}
}

var (
	_ router.F21Backend = (*Backend)(nil)
)

// ---- Connections (3-tier) -------------------------------------------------

func (b *Backend) ListOrgConnections(ctx context.Context) ([]router.F21OrgConnection, error) {
	if b == nil || b.Connections == nil {
		return nil, ErrUnavailable
	}
	rows, err := b.Connections.ListOrgConnections(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]router.F21OrgConnection, 0, len(rows))
	for _, c := range rows {
		out = append(out, router.F21OrgConnection{
			ID: c.ID, TenantID: c.TenantID, Provider: c.Provider, DisplayName: c.DisplayName,
			AuthKind: c.AuthKind, SecretRef: c.SecretRef, Status: c.Status, LastError: c.LastError,
			CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		})
	}
	return out, nil
}

func (b *Backend) GetOrgConnection(ctx context.Context, id string) (router.F21OrgConnection, error) {
	if b == nil || b.Connections == nil {
		return router.F21OrgConnection{}, ErrUnavailable
	}
	c, err := b.Connections.GetOrgConnection(ctx, id)
	if err != nil {
		return router.F21OrgConnection{}, err
	}
	return router.F21OrgConnection{
		ID: c.ID, TenantID: c.TenantID, Provider: c.Provider, DisplayName: c.DisplayName,
		AuthKind: c.AuthKind, SecretRef: c.SecretRef, Status: c.Status, LastError: c.LastError,
		CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}, nil
}

func (b *Backend) CreateOrgConnection(ctx context.Context, in router.F21OrgConnection) (router.F21OrgConnection, error) {
	if b == nil || b.Connections == nil {
		return router.F21OrgConnection{}, ErrUnavailable
	}
	if in.ID == "" {
		var err error
		in.ID, err = newID("conn_")
		if err != nil {
			return router.F21OrgConnection{}, err
		}
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = b.clock()
	}
	if in.UpdatedAt.IsZero() {
		in.UpdatedAt = b.clock()
	}
	if in.Status == "" {
		in.Status = connections.StatusActive
	}
	c := connections.OrgConnection{
		ID: in.ID, TenantID: in.TenantID, Provider: in.Provider, DisplayName: in.DisplayName,
		AuthKind: in.AuthKind, SecretRef: in.SecretRef, Status: in.Status, LastError: in.LastError,
		CreatedBy: in.CreatedBy, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
	}
	if err := b.Connections.CreateOrgConnection(ctx, c); err != nil {
		return router.F21OrgConnection{}, err
	}
	return in, nil
}

func (b *Backend) ListWorkspaceConnections(ctx context.Context, workspaceID string) ([]router.F21WorkspaceConnection, error) {
	if b == nil || b.Connections == nil {
		return nil, ErrUnavailable
	}
	rows, err := b.Connections.ListWorkspaceConnections(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]router.F21WorkspaceConnection, 0, len(rows))
	for _, c := range rows {
		out = append(out, router.F21WorkspaceConnection{
			ID: c.ID, WorkspaceID: c.WorkspaceID, ConnectionID: c.ConnectionID,
			Alias: c.Alias, Enabled: c.Enabled, GrantedBy: c.GrantedBy, CreatedAt: c.CreatedAt,
		})
	}
	return out, nil
}

func (b *Backend) BindWorkspaceConnection(ctx context.Context, in router.F21WorkspaceConnection) (router.F21WorkspaceConnection, error) {
	if b == nil || b.Connections == nil {
		return router.F21WorkspaceConnection{}, ErrUnavailable
	}
	if in.ID == "" {
		var err error
		in.ID, err = newID("wconn_")
		if err != nil {
			return router.F21WorkspaceConnection{}, err
		}
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = b.clock()
	}
	if !in.Enabled {
		in.Enabled = true
	}
	c := connections.WorkspaceConnection{
		ID: in.ID, WorkspaceID: in.WorkspaceID, ConnectionID: in.ConnectionID,
		Alias: in.Alias, Enabled: in.Enabled, GrantedBy: in.GrantedBy, CreatedAt: in.CreatedAt,
	}
	if err := b.Connections.CreateWorkspaceConnection(ctx, c); err != nil {
		return router.F21WorkspaceConnection{}, err
	}
	return in, nil
}

// ---- Dynamic DB -----------------------------------------------------------

func (b *Backend) ListTables(ctx context.Context, workspaceID string) ([]router.F21Table, error) {
	if b == nil || b.Data == nil {
		return nil, ErrUnavailable
	}
	rows, err := b.Data.ListTables(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]router.F21Table, 0, len(rows))
	for _, t := range rows {
		ft, ferr := b.Data.ListFields(ctx, t.ID)
		if ferr != nil {
			return nil, ferr
		}
		out = append(out, mapTable(t, ft))
	}
	return out, nil
}

func (b *Backend) GetTable(ctx context.Context, workspaceID, slug string) (router.F21Table, error) {
	if b == nil || b.Data == nil {
		return router.F21Table{}, ErrUnavailable
	}
	t, err := b.Data.GetTable(ctx, workspaceID, slug)
	if err != nil {
		return router.F21Table{}, err
	}
	ft, err := b.Data.ListFields(ctx, t.ID)
	if err != nil {
		return router.F21Table{}, err
	}
	return mapTable(t, ft), nil
}

func mapTable(t data.Table, fields []data.Field) router.F21Table {
	out := router.F21Table{
		ID: t.ID, WorkspaceID: t.WorkspaceID, Slug: t.Slug, DisplayName: t.DisplayName,
		SchemaVersion: t.SchemaVersion, AccessPolicy: t.AccessPolicy, CreatedAt: t.CreatedAt,
		Fields: make([]router.F21Field, 0, len(fields)),
	}
	for _, f := range fields {
		out.Fields = append(out.Fields, router.F21Field{
			ID: f.ID, TableID: f.TableID, Name: f.Name, FieldType: f.FieldType,
			Config: f.Config, Required: f.Required,
		})
	}
	return out
}

func (b *Backend) CreateTable(ctx context.Context, in router.F21Table) (router.F21Table, error) {
	if b == nil || b.Data == nil {
		return router.F21Table{}, ErrUnavailable
	}
	if in.ID == "" {
		var err error
		in.ID, err = newID("wtbl_")
		if err != nil {
			return router.F21Table{}, err
		}
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = b.clock()
	}
	if in.SchemaVersion == 0 {
		in.SchemaVersion = 1
	}
	t := data.Table{
		ID: in.ID, WorkspaceID: in.WorkspaceID, Slug: in.Slug, DisplayName: in.DisplayName,
		SchemaVersion: in.SchemaVersion, AccessPolicy: in.AccessPolicy, CreatedAt: in.CreatedAt,
	}
	if err := b.Data.CreateTable(ctx, t); err != nil {
		return router.F21Table{}, err
	}
	for _, f := range in.Fields {
		if f.ID == "" {
			f.ID, _ = newID("wfld_")
		}
		if f.TableID == "" {
			f.TableID = t.ID
		}
		cfg := data.NormalizeAIFieldConfig(f.Config)
		if err := b.Data.CreateField(ctx, data.Field{
			ID: f.ID, TableID: f.TableID, Name: f.Name, FieldType: f.FieldType,
			Config: cfg, Required: f.Required,
		}); err != nil {
			// Do not leave a table with only some of its fields.
			if derr := b.Data.DeleteTable(context.WithoutCancel(ctx), t.WorkspaceID, t.ID); derr != nil {
				err = errors.Join(err, derr)
			}
			return router.F21Table{}, err
		}
	}
	return b.GetTable(ctx, in.WorkspaceID, in.Slug)
}

func (b *Backend) ImportTable(ctx context.Context, workspaceID, slug, csv string, rows []map[string]any) (router.F21ImportResult, error) {
	if b == nil || b.DataSvc == nil {
		return router.F21ImportResult{}, ErrUnavailable
	}
	p := principalFor(workspaceID, "usr_importer")
	if len(rows) > 0 && strings.TrimSpace(csv) == "" {
		imported, rejected := 0, 0
		for _, row := range rows {
			if _, err := b.DataSvc.CreateRecord(ctx, p, workspaceID, slug, row); err != nil {
				rejected++
			} else {
				imported++
			}
		}
		return router.F21ImportResult{Imported: imported, Rejected: rejected}, nil
	}
	n, err := b.DataSvc.ImportCSV(ctx, p, workspaceID, slug, strings.NewReader(csv))
	if err != nil {
		return router.F21ImportResult{}, err
	}
	return router.F21ImportResult{Imported: n, Rejected: 0}, nil
}

func mapRecord(r data.Record) router.F21Record {
	return router.F21Record{
		ID: r.ID, WorkspaceID: r.WorkspaceID, TableID: r.TableID, Data: r.Data,
		Version: r.Version, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (b *Backend) ListRecords(ctx context.Context, workspaceID, slug string, filter map[string]any, limit, offset int) ([]router.F21Record, error) {
	if b == nil || b.DataSvc == nil {
		return nil, ErrUnavailable
	}
	rows, err := b.DataSvc.ListRecords(ctx, principalFor(workspaceID, "usr_reader"), workspaceID, slug)
	if err != nil {
		return nil, err
	}
	out := make([]router.F21Record, 0, len(rows))
	for _, r := range rows {
		if len(filter) > 0 && !recordMatches(r.Data, filter) {
			continue
		}
		out = append(out, mapRecord(r))
	}
	if offset > 0 {
		if offset >= len(out) {
			return []router.F21Record{}, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func recordMatches(d, filter map[string]any) bool {
	for k, v := range filter {
		if got, ok := d[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func (b *Backend) CreateRecord(ctx context.Context, workspaceID, slug string, d map[string]any, principalID string) (router.F21Record, error) {
	if b == nil || b.DataSvc == nil {
		return router.F21Record{}, ErrUnavailable
	}
	r, err := b.DataSvc.CreateRecord(ctx, principalFor(workspaceID, principalID), workspaceID, slug, d)
	return mapRecord(r), err
}

func (b *Backend) UpdateRecord(ctx context.Context, workspaceID, slug, recordID string, d map[string]any, principalID string) (router.F21Record, error) {
	if b == nil || b.DataSvc == nil {
		return router.F21Record{}, ErrUnavailable
	}
	r, err := b.DataSvc.UpdateRecord(ctx, principalFor(workspaceID, principalID), workspaceID, slug, recordID, d, true)
	return mapRecord(r), err
}

func (b *Backend) DeleteRecord(ctx context.Context, workspaceID, slug, recordID, principalID string) error {
	if b == nil || b.DataSvc == nil {
		return ErrUnavailable
	}
	return b.DataSvc.DeleteRecord(ctx, principalFor(workspaceID, principalID), workspaceID, slug, recordID)
}

func (b *Backend) TestSample(ctx context.Context, workspaceID, fieldID string, recordIDs []string, limit int) (router.F21SampleResult, error) {
	if b == nil || b.Data == nil {
		return router.F21SampleResult{}, ErrUnavailable
	}
	// Test on sample is deterministic preview of the first <=5 records; no AI
	// spend is incurred unless a caller attaches an AIRunner in the service.
	if limit <= 0 || limit > data.MaxTestSample {
		limit = data.MaxTestSample
	}
	tables, err := b.Data.ListTables(ctx, workspaceID)
	if err != nil {
		return router.F21SampleResult{}, err
	}
	samples := make([]map[string]any, 0, limit)
	for _, t := range tables {
		fields, ferr := b.Data.ListFields(ctx, t.ID)
		if ferr != nil {
			return router.F21SampleResult{}, ferr
		}
		found := false
		for _, f := range fields {
			if f.ID == fieldID {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		rows, rerr := b.Data.ListRecords(ctx, workspaceID, t.ID)
		if rerr != nil {
			return router.F21SampleResult{}, rerr
		}
		for _, r := range rows {
			if len(recordIDs) > 0 && !contains(recordIDs, r.ID) {
				continue
			}
			samples = append(samples, map[string]any{"record_id": r.ID, "data": r.Data})
			if len(samples) >= limit {
				break
			}
		}
		break
	}
	return router.F21SampleResult{FieldID: fieldID, Evaluated: len(samples), Samples: samples}, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ---- Backups & Safe Clone --------------------------------------------------

func (b *Backend) ListSnapshots(ctx context.Context, workspaceID string) ([]router.F21Snapshot, error) {
	if b == nil || b.Backups == nil {
		return nil, ErrUnavailable
	}
	// Snapshot store reads via Snapshot/Restore; use the service's snapshot list seam.
	ss, err := b.SnapshotStore.List(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]router.F21Snapshot, 0, len(ss))
	for _, s := range ss {
		out = append(out, router.F21Snapshot{
			ID: s.ID, WorkspaceID: s.WorkspaceID, Name: s.Name, Kind: s.Kind,
			TableCount: s.TableCount, RecordCount: s.RecordCount, StorageKey: s.StorageKey,
			CreatedBy: s.CreatedBy, CreatedAt: s.CreatedAt,
		})
	}
	return out, nil
}

func (b *Backend) CreateSnapshot(ctx context.Context, in router.F21Snapshot) (router.F21Snapshot, error) {
	if b == nil || b.Backups == nil {
		return router.F21Snapshot{}, ErrUnavailable
	}
	s, err := b.Backups.Snapshot(ctx, in.WorkspaceID, in.Name, in.Kind, in.CreatedBy)
	if err != nil {
		return router.F21Snapshot{}, err
	}
	return router.F21Snapshot{
		ID: s.ID, WorkspaceID: s.WorkspaceID, Name: s.Name, Kind: s.Kind,
		TableCount: s.TableCount, RecordCount: s.RecordCount, StorageKey: s.StorageKey,
		CreatedBy: s.CreatedBy, CreatedAt: s.CreatedAt,
	}, nil
}

func (b *Backend) RestoreSnapshot(ctx context.Context, workspaceID, snapshotID string, preview bool) (router.F21RestoreResult, error) {
	if b == nil || b.Backups == nil {
		return router.F21RestoreResult{}, ErrUnavailable
	}
	r, err := b.Backups.Restore(ctx, workspaceID, snapshotID, preview, "usr_admin")
	if err != nil {
		return router.F21RestoreResult{}, err
	}
	return router.F21RestoreResult{
		Preview: r.Preview, SnapshotID: r.SnapshotID, SafetySnapshotID: r.SafetySnapshotID,
		TablesRestored: r.TableCount, RecordsRestored: r.RecordCount,
		Diff: map[string]any{"tables": r.Tables, "record_count": r.RecordCount},
	}, nil
}

func (b *Backend) CloneWorkspace(ctx context.Context, workspaceID, targetWorkspaceID string, copyRecords, copyHistory bool) (router.F21CloneResult, error) {
	if b == nil || b.Backups == nil {
		return router.F21CloneResult{}, ErrUnavailable
	}
	_, err := b.Backups.Clone(ctx, workspaceID, targetWorkspaceID, backups.CloneOptions{
		CopyRecords: copyRecords, CopyHistory: copyHistory,
	}, "usr_admin")
	if err != nil {
		return router.F21CloneResult{}, err
	}
	return router.F21CloneResult{
		WorkspaceID: targetWorkspaceID, SourceWorkspaceID: workspaceID,
		CopyRecords: copyRecords, CopyHistory: copyHistory,
		AutomationStatus: "unpublished",
	}, nil
}

// ---- Outbound Webhooks -----------------------------------------------------

func (b *Backend) ListWebhooks(ctx context.Context, workspaceID string) ([]router.F21OutboundWebhook, error) {
	if b == nil || b.Webhooks == nil {
		return nil, ErrUnavailable
	}
	rows, err := b.Webhooks.List(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]router.F21OutboundWebhook, 0, len(rows))
	for _, w := range rows {
		out = append(out, router.F21OutboundWebhook{
			ID: w.ID, WorkspaceID: w.WorkspaceID, TargetURL: w.TargetURL,
			EventTypes: w.EventTypes, SecretRef: w.SecretRef, Enabled: w.Enabled,
			CreatedBy: w.CreatedBy, CreatedAt: w.CreatedAt,
		})
	}
	return out, nil
}

func (b *Backend) CreateWebhook(ctx context.Context, in router.F21OutboundWebhook) (router.F21OutboundWebhook, error) {
	if b == nil || b.Webhooks == nil {
		return router.F21OutboundWebhook{}, ErrUnavailable
	}
	if in.ID == "" {
		var err error
		in.ID, err = newID("owh_")
		if err != nil {
			return router.F21OutboundWebhook{}, err
		}
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = b.clock()
	}
	if !in.Enabled {
		in.Enabled = true
	}
	if ref := strings.TrimSpace(in.SecretRef); ref != "" {
		if !strings.HasPrefix(ref, "vault:") && !strings.HasPrefix(ref, "env:") && !strings.HasPrefix(ref, "kms:") {
			return router.F21OutboundWebhook{}, webhooks.ErrInvalidInput
		}
	}
	if err := b.Webhooks.Create(ctx, webhooks.Webhook{
		ID: in.ID, WorkspaceID: in.WorkspaceID, TargetURL: in.TargetURL,
		EventTypes: in.EventTypes, SecretRef: in.SecretRef, Enabled: in.Enabled,
		CreatedBy: in.CreatedBy, CreatedAt: in.CreatedAt,
	}); err != nil {
		return router.F21OutboundWebhook{}, err
	}
	return in, nil
}

func (b *Backend) DeleteWebhook(ctx context.Context, workspaceID, webhookID string) error {
	if b == nil || b.Webhooks == nil {
		return ErrUnavailable
	}
	return b.Webhooks.Delete(ctx, workspaceID, webhookID)
}

// ---- Security Scans --------------------------------------------------------

func mapScan(s security.Scan, findings []security.Finding) router.F21Scan {
	out := router.F21Scan{
		ID: s.ID, WorkspaceID: s.WorkspaceID, FactoryID: s.FactoryID, RunID: s.RunID,
		Status: s.Status, Counts: s.Counts, StartedBy: s.StartedBy, CreatedAt: s.CreatedAt,
		Findings: make([]router.F21Finding, 0, len(findings)),
	}
	if s.CompletedAt != nil {
		out.CompletedAt = *s.CompletedAt
	}
	for _, f := range findings {
		out.Findings = append(out.Findings, router.F21Finding{
			ID: f.ID, ScanID: f.ScanID, WorkspaceID: f.WorkspaceID, Severity: f.Severity,
			RuleID: f.RuleID, Title: f.Title, Description: f.Description,
			FilePath: f.FilePath, LineNo: f.LineNo, Status: f.Status,
			FixWorkItemID: f.FixWorkItemID, IgnoreReason: f.IgnoreReason,
			UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt,
		})
	}
	return out
}

func (b *Backend) CreateScan(ctx context.Context, in router.F21Scan) (router.F21Scan, error) {
	if b == nil || b.SecuritySvc == nil {
		return router.F21Scan{}, ErrUnavailable
	}
	s, err := b.SecuritySvc.StartScan(ctx, principalFor(in.WorkspaceID, in.StartedBy), in.WorkspaceID, in.FactoryID)
	if err != nil {
		return router.F21Scan{}, err
	}
	return b.GetScan(ctx, in.WorkspaceID, s.ID)
}

func (b *Backend) GetScan(ctx context.Context, workspaceID, scanID string) (router.F21Scan, error) {
	if b == nil || b.SecuritySvc == nil {
		return router.F21Scan{}, ErrUnavailable
	}
	s, err := b.SecurityStore.GetScan(ctx, workspaceID, scanID)
	if err != nil {
		return router.F21Scan{}, err
	}
	findings, err := b.SecurityStore.ListFindings(ctx, workspaceID, scanID, "")
	if err != nil {
		return router.F21Scan{}, err
	}
	return mapScan(s, findings), nil
}

func (b *Backend) FixFinding(ctx context.Context, workspaceID, findingID, principalID string) (router.F21Finding, error) {
	if b == nil || b.SecuritySvc == nil {
		return router.F21Finding{}, ErrUnavailable
	}
	factoryID := b.resolveFindingFactoryID(ctx, workspaceID, findingID)
	f, _, err := b.SecuritySvc.Fix(ctx, principalFor(workspaceID, principalID), workspaceID, findingID, factoryID)
	if err != nil {
		return router.F21Finding{}, err
	}
	return router.F21Finding{
		ID: f.ID, ScanID: f.ScanID, WorkspaceID: f.WorkspaceID, Severity: f.Severity,
		RuleID: f.RuleID, Title: f.Title, Description: f.Description,
		FilePath: f.FilePath, LineNo: f.LineNo, Status: f.Status,
		FixWorkItemID: f.FixWorkItemID, IgnoreReason: f.IgnoreReason,
		UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt,
	}, nil
}

func (b *Backend) IgnoreFinding(ctx context.Context, workspaceID, findingID, reason, principalID string) (router.F21Finding, error) {
	if b == nil || b.SecuritySvc == nil {
		return router.F21Finding{}, ErrUnavailable
	}
	f, err := b.SecuritySvc.Ignore(ctx, principalFor(workspaceID, principalID), workspaceID, findingID, reason)
	if err != nil {
		return router.F21Finding{}, err
	}
	return router.F21Finding{
		ID: f.ID, ScanID: f.ScanID, WorkspaceID: f.WorkspaceID, Severity: f.Severity,
		RuleID: f.RuleID, Title: f.Title, Description: f.Description,
		FilePath: f.FilePath, LineNo: f.LineNo, Status: f.Status,
		FixWorkItemID: f.FixWorkItemID, IgnoreReason: f.IgnoreReason,
		UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt,
	}, nil
}

func (b *Backend) ReopenFinding(ctx context.Context, workspaceID, findingID, principalID string) (router.F21Finding, error) {
	if b == nil || b.SecuritySvc == nil {
		return router.F21Finding{}, ErrUnavailable
	}
	f, err := b.SecuritySvc.Reopen(ctx, principalFor(workspaceID, principalID), workspaceID, findingID)
	if err != nil {
		return router.F21Finding{}, err
	}
	return router.F21Finding{
		ID: f.ID, ScanID: f.ScanID, WorkspaceID: f.WorkspaceID, Severity: f.Severity,
		RuleID: f.RuleID, Title: f.Title, Description: f.Description,
		FilePath: f.FilePath, LineNo: f.LineNo, Status: f.Status,
		FixWorkItemID: f.FixWorkItemID, IgnoreReason: f.IgnoreReason,
		UpdatedBy: f.UpdatedBy, UpdatedAt: f.UpdatedAt,
	}, nil
}

// ---- Preview proxy (F20.1) ------------------------------------------------

func (b *Backend) GetArtifact(ctx context.Context, artID string) (router.F21PreviewArtifact, error) {
	if b == nil || b.Preview == nil {
		return router.F21PreviewArtifact{}, ErrUnavailable
	}
	t, err := b.Preview.GetTarget(ctx, artID)
	if err != nil {
		return router.F21PreviewArtifact{}, err
	}
	return router.F21PreviewArtifact{
		ID: t.ArtifactID, WorkspaceID: t.WorkspaceID, CreatorID: t.CreatorID,
		Scope: t.Scope, Published: t.PublishedBy != "", PublishedBy: t.PublishedBy,
		TunnelID: t.UpstreamID,
	}, nil
}

func (b *Backend) IsTunnelRegistered(ctx context.Context, tunnelID string) (bool, error) {
	if b == nil || b.Preview == nil {
		return false, ErrUnavailable
	}
	_, err := b.Preview.GetUpstream(ctx, "", tunnelID)
	if err != nil {
		return false, nil
	}
	return true, nil
}

func (b *Backend) Proxy(ctx context.Context, tunnelID, reqPath, method string, headers map[string]string, body []byte) (router.F21ProxyResponse, error) {
	if b == nil || b.Preview == nil {
		return router.F21ProxyResponse{}, ErrUnavailable
	}
	u, err := b.Preview.GetUpstream(ctx, "", tunnelID)
	if err != nil {
		return router.F21ProxyResponse{}, err
	}
	base := strings.TrimRight(u.BaseURL, "/")
	target := base + "/" + strings.TrimLeft(reqPath, "/")
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return router.F21ProxyResponse{}, err
	}
	for k, v := range headers {
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Cookie") {
			continue // never forward caller credentials to the upstream tunnel
		}
		req.Header.Set(k, v)
	}
	resp, err := b.proxyHTTPClient().Do(req)
	if err != nil {
		return router.F21ProxyResponse{}, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyResponseBytes+1))
	if err != nil {
		return router.F21ProxyResponse{}, err
	}
	if len(out) > maxProxyResponseBytes {
		return router.F21ProxyResponse{}, errors.New("upstream preview response exceeds 32 MiB limit")
	}
	h := map[string]string{}
	for k, v := range resp.Header {
		if len(v) > 0 {
			h[k] = v[0]
		}
	}
	return router.F21ProxyResponse{Status: resp.StatusCode, Headers: h, Body: out}, nil
}

// ---- helpers ---------------------------------------------------------------

func newID(prefix string) (string, error) { return workspace.NewID(prefix) }

type coreDataAdapter struct{ store data.Store }

func (a *coreDataAdapter) LoadWorkspace(ctx context.Context, workspaceID string) (data.WorkspaceData, error) {
	return a.store.LoadWorkspace(ctx, workspaceID)
}
func (a *coreDataAdapter) ReplaceWorkspace(ctx context.Context, workspaceID string, d data.WorkspaceData) error {
	return a.store.ReplaceWorkspace(ctx, workspaceID, d)
}
func (a *coreDataAdapter) ReplaceOutbox(ctx context.Context, workspaceID string, rows []data.OutboxRow) error {
	return a.store.ReplaceOutbox(ctx, workspaceID, rows)
}
