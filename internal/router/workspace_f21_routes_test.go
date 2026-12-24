// Package router - F21 HTTP routes + MCP + preview proxy tests (spec §5.2, §5.3, §6, §7).
package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/gofiber/fiber/v3"
)

const (
	f21WSA = "ws_alpha"
	f21WSB = "ws_beta"
)

// f21Fake is a complete in-memory F21Backend used only by these tests.
type f21Fake struct {
	orgConns  map[string]F21OrgConnection
	wsConns   map[string]F21WorkspaceConnection
	tables    map[string]F21Table
	records   map[string]F21Record
	snapshots map[string]F21Snapshot
	restores  []f21RestoreCall
	webhooks  map[string]F21OutboundWebhook
	scans     map[string]F21Scan
	findings  map[string]F21Finding
	artifacts map[string]F21PreviewArtifact
	tunnels   map[string]bool
	seq       int
	now       time.Time
}

type f21RestoreCall struct {
	WorkspaceID string
	SnapshotID  string
	Preview     bool
}

func newF21Fake() *f21Fake {
	return &f21Fake{
		orgConns: map[string]F21OrgConnection{}, wsConns: map[string]F21WorkspaceConnection{},
		tables: map[string]F21Table{}, records: map[string]F21Record{},
		snapshots: map[string]F21Snapshot{}, webhooks: map[string]F21OutboundWebhook{},
		scans: map[string]F21Scan{}, findings: map[string]F21Finding{},
		artifacts: map[string]F21PreviewArtifact{}, tunnels: map[string]bool{},
		now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
	}
}

func (f *f21Fake) nextID(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s_%04d", prefix, f.seq)
}

func (f *f21Fake) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if host == "hooks.example.com" {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	if host == "private.example.com" {
		return []net.IP{net.ParseIP("10.0.0.7")}, nil
	}
	return nil, fmt.Errorf("dns unavailable")
}

func (f *f21Fake) ListOrgConnections(context.Context) ([]F21OrgConnection, error) {
	out := []F21OrgConnection{}
	for _, v := range f.orgConns {
		out = append(out, v)
	}
	return out, nil
}
func (f *f21Fake) GetOrgConnection(_ context.Context, id string) (F21OrgConnection, error) {
	c, ok := f.orgConns[id]
	if !ok {
		return F21OrgConnection{}, fmt.Errorf("not found")
	}
	return c, nil
}
func (f *f21Fake) CreateOrgConnection(_ context.Context, in F21OrgConnection) (F21OrgConnection, error) {
	in.ID = f.nextID("conn")
	in.CreatedAt = f.now
	in.UpdatedAt = f.now
	f.orgConns[in.ID] = in
	return in, nil
}
func (f *f21Fake) ListWorkspaceConnections(_ context.Context, wsID string) ([]F21WorkspaceConnection, error) {
	out := []F21WorkspaceConnection{}
	for _, v := range f.wsConns {
		if v.WorkspaceID == wsID {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *f21Fake) BindWorkspaceConnection(_ context.Context, in F21WorkspaceConnection) (F21WorkspaceConnection, error) {
	in.ID = f.nextID("wconn")
	in.CreatedAt = f.now
	f.wsConns[in.ID] = in
	return in, nil
}

func (f *f21Fake) ListTables(_ context.Context, wsID string) ([]F21Table, error) {
	out := []F21Table{}
	for _, v := range f.tables {
		if v.WorkspaceID == wsID {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *f21Fake) GetTable(_ context.Context, wsID, slug string) (F21Table, error) {
	t, ok := f.tables[wsID+"/"+slug]
	if !ok || t.WorkspaceID != wsID {
		return F21Table{}, fmt.Errorf("not found")
	}
	return t, nil
}
func (f *f21Fake) CreateTable(_ context.Context, in F21Table) (F21Table, error) {
	in.ID = f.nextID("wtbl")
	in.CreatedAt = f.now
	f.tables[in.WorkspaceID+"/"+in.Slug] = in
	return in, nil
}
func (f *f21Fake) ImportTable(_ context.Context, wsID, slug, csv string, rows []map[string]any) (F21ImportResult, error) {
	if _, ok := f.tables[wsID+"/"+slug]; !ok {
		return F21ImportResult{}, fmt.Errorf("not found")
	}
	n := len(rows)
	if n == 0 && csv != "" {
		n = 1
	}
	return F21ImportResult{Imported: n, RecordIDs: []string{f.nextID("wrec")}}, nil
}
func (f *f21Fake) ListRecords(_ context.Context, wsID, slug string, _ map[string]any, limit, offset int) ([]F21Record, error) {
	out := []F21Record{}
	for _, r := range f.records {
		if r.WorkspaceID == wsID {
			out = append(out, r)
		}
	}
	if offset >= len(out) {
		return []F21Record{}, nil
	}
	out = out[offset:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (f *f21Fake) CreateRecord(_ context.Context, wsID, slug string, data map[string]any, principalID string) (F21Record, error) {
	if _, ok := f.tables[wsID+"/"+slug]; !ok {
		return F21Record{}, fmt.Errorf("not found")
	}
	r := F21Record{
		ID: f.nextID("wrec"), WorkspaceID: wsID, TableID: "wtbl_" + slug,
		Data: data, Version: 1, CreatedBy: principalID, UpdatedBy: principalID,
		CreatedAt: f.now, UpdatedAt: f.now,
	}
	f.records[r.ID] = r
	return r, nil
}
func (f *f21Fake) UpdateRecord(_ context.Context, wsID, slug, recordID string, data map[string]any, principalID string) (F21Record, error) {
	r, ok := f.records[recordID]
	if !ok || r.WorkspaceID != wsID {
		return F21Record{}, fmt.Errorf("not found")
	}
	r.Data = data
	r.Version++
	r.UpdatedBy = principalID
	r.UpdatedAt = f.now
	f.records[recordID] = r
	return r, nil
}
func (f *f21Fake) DeleteRecord(_ context.Context, wsID, slug, recordID, _ string) error {
	r, ok := f.records[recordID]
	if !ok || r.WorkspaceID != wsID {
		return fmt.Errorf("not found")
	}
	delete(f.records, recordID)
	return nil
}
func (f *f21Fake) TestSample(_ context.Context, wsID, fieldID string, recordIDs []string, limit int) (F21SampleResult, error) {
	n := len(recordIDs)
	if n == 0 {
		n = limit
	}
	if n > 5 {
		n = 5
	}
	return F21SampleResult{FieldID: fieldID, Evaluated: n, Samples: []map[string]any{{"sample": "ok"}}}, nil
}

func (f *f21Fake) ListSnapshots(_ context.Context, wsID string) ([]F21Snapshot, error) {
	out := []F21Snapshot{}
	for _, v := range f.snapshots {
		if v.WorkspaceID == wsID {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *f21Fake) CreateSnapshot(_ context.Context, in F21Snapshot) (F21Snapshot, error) {
	in.ID = f.nextID("wbsnap")
	in.CreatedAt = f.now
	f.snapshots[in.ID] = in
	return in, nil
}
func (f *f21Fake) RestoreSnapshot(_ context.Context, wsID, snapshotID string, preview bool) (F21RestoreResult, error) {
	s, ok := f.snapshots[snapshotID]
	if !ok || s.WorkspaceID != wsID {
		return F21RestoreResult{}, fmt.Errorf("not found")
	}
	f.restores = append(f.restores, f21RestoreCall{WorkspaceID: wsID, SnapshotID: snapshotID, Preview: preview})
	res := F21RestoreResult{Preview: preview, SnapshotID: snapshotID, TablesRestored: s.TableCount}
	if !preview {
		safety := F21Snapshot{
			WorkspaceID: wsID, Name: "pre_restore_safety_" + snapshotID,
			Kind: "pre_restore_safety", CreatedBy: "sys", CreatedAt: f.now,
		}
		safety.ID = f.nextID("wbsnap")
		f.snapshots[safety.ID] = safety
		res.SafetySnapshotID = safety.ID
	}
	return res, nil
}
func (f *f21Fake) CloneWorkspace(_ context.Context, wsID, target string, copyRecords, copyHistory bool) (F21CloneResult, error) {
	if target == "" {
		target = wsID + "_clone"
	}
	return F21CloneResult{
		WorkspaceID: target, SourceWorkspaceID: wsID,
		CopyRecords: copyRecords, CopyHistory: copyHistory, AutomationStatus: "unpublished",
	}, nil
}

func (f *f21Fake) ListWebhooks(_ context.Context, wsID string) ([]F21OutboundWebhook, error) {
	out := []F21OutboundWebhook{}
	for _, v := range f.webhooks {
		if v.WorkspaceID == wsID {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *f21Fake) CreateWebhook(_ context.Context, in F21OutboundWebhook) (F21OutboundWebhook, error) {
	in.ID = f.nextID("owh")
	in.CreatedAt = f.now
	f.webhooks[in.ID] = in
	return in, nil
}
func (f *f21Fake) DeleteWebhook(_ context.Context, wsID, id string) error {
	w, ok := f.webhooks[id]
	if !ok || w.WorkspaceID != wsID {
		return fmt.Errorf("not found")
	}
	delete(f.webhooks, id)
	return nil
}

func (f *f21Fake) CreateScan(_ context.Context, in F21Scan) (F21Scan, error) {
	in.ID = f.nextID("sscan")
	in.Status = "queued"
	in.CreatedAt = f.now
	f.scans[in.ID] = in
	return in, nil
}
func (f *f21Fake) GetScan(_ context.Context, wsID, scanID string) (F21Scan, error) {
	s, ok := f.scans[scanID]
	if !ok || s.WorkspaceID != wsID {
		return F21Scan{}, fmt.Errorf("not found")
	}
	out := s
	out.Findings = []F21Finding{}
	for _, fnd := range f.findings {
		if fnd.ScanID == scanID && fnd.WorkspaceID == wsID {
			out.Findings = append(out.Findings, fnd)
		}
	}
	return out, nil
}
func (f *f21Fake) FixFinding(_ context.Context, wsID, findingID, principalID string) (F21Finding, error) {
	fnd, ok := f.findings[findingID]
	if !ok || fnd.WorkspaceID != wsID {
		return F21Finding{}, fmt.Errorf("not found")
	}
	fnd.Status = "fixing"
	fnd.FixWorkItemID = f.nextID("wi")
	fnd.UpdatedBy = principalID
	fnd.UpdatedAt = f.now
	f.findings[findingID] = fnd
	return fnd, nil
}
func (f *f21Fake) IgnoreFinding(_ context.Context, wsID, findingID, reason, principalID string) (F21Finding, error) {
	fnd, ok := f.findings[findingID]
	if !ok || fnd.WorkspaceID != wsID {
		return F21Finding{}, fmt.Errorf("not found")
	}
	fnd.Status = "ignored"
	fnd.IgnoreReason = reason
	fnd.UpdatedBy = principalID
	fnd.UpdatedAt = f.now
	f.findings[findingID] = fnd
	return fnd, nil
}
func (f *f21Fake) ReopenFinding(_ context.Context, wsID, findingID, principalID string) (F21Finding, error) {
	fnd, ok := f.findings[findingID]
	if !ok || fnd.WorkspaceID != wsID {
		return F21Finding{}, fmt.Errorf("not found")
	}
	fnd.Status = "open"
	fnd.IgnoreReason = ""
	fnd.UpdatedBy = principalID
	fnd.UpdatedAt = f.now
	f.findings[findingID] = fnd
	return fnd, nil
}

func (f *f21Fake) GetArtifact(_ context.Context, artID string) (F21PreviewArtifact, error) {
	a, ok := f.artifacts[artID]
	if !ok {
		return F21PreviewArtifact{}, fmt.Errorf("not found")
	}
	return a, nil
}
func (f *f21Fake) IsTunnelRegistered(_ context.Context, tunnelID string) (bool, error) {
	return f.tunnels[tunnelID], nil
}
func (f *f21Fake) Proxy(_ context.Context, tunnelID, reqPath, _ string, _ map[string]string, _ []byte) (F21ProxyResponse, error) {
	if !f.tunnels[tunnelID] {
		return F21ProxyResponse{}, fmt.Errorf("unregistered tunnel")
	}
	return F21ProxyResponse{
		Status: http.StatusOK,
		Headers: map[string]string{
			"Content-Type": "text/html; charset=utf-8",
			"X-Tunnel":     tunnelID,
		},
		Body: []byte("preview:" + reqPath),
	}, nil
}

type f21Ledger struct{ events []audit.Event }

func (l *f21Ledger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}
func (l *f21Ledger) Replay(context.Context, int64, int) ([]audit.Event, error) { return l.events, nil }
func (l *f21Ledger) ReplayChain(context.Context, int64, int) ([]audit.ChainRow, error) {
	return nil, nil
}
func (l *f21Ledger) Close() error { return nil }

type f21ApprovalStore struct{ created []capability.Approval }

func (s *f21ApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.created = append(s.created, a)
	return nil
}
func (s *f21ApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	for _, a := range s.created {
		if a.ID == id {
			return a, nil
		}
	}
	return capability.Approval{}, fmt.Errorf("not found")
}
func (s *f21ApprovalStore) List(context.Context, capability.ApprovalState, string) ([]capability.Approval, error) {
	return s.created, nil
}
func (s *f21ApprovalStore) Update(context.Context, capability.Approval) error { return nil }

type f21Fixture struct {
	app    *fiber.App
	idp    *auth.MockProvider
	fake   *f21Fake
	ledger *f21Ledger
	deps   F21Deps
	adminA string
	userA  string
	adminB string
}

func newF21Fixture(t *testing.T) *f21Fixture {
	t.Helper()
	idp := auth.NewMockProvider([]byte("f21-test-secret-key-32-bytes-long"), "f21-issuer", "f21-aud")
	fake := newF21Fake()
	ledger := &f21Ledger{}
	deps := F21DepsFromBackend(fake)
	deps.Ledger = ledger
	deps.LookupIP = fake.LookupIP
	deps.Now = func() time.Time { return fake.now }

	app := fiber.New()
	RegisterWorkspaceF21Routes(app, NewAPIGroup(app, idp, ledger), idp, ledger, deps)

	issue := func(id string, workspaces []string, admin bool) string {
		p := auth.Principal{ID: id, Kind: auth.KindHuman, Workspaces: workspaces}
		if admin {
			p.Groups = []string{"admin"}
		}
		tok, err := idp.Issue(p)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	f := &f21Fixture{
		app: app, idp: idp, fake: fake, ledger: ledger, deps: deps,
		adminA: issue("usr_admin_a", []string{f21WSA}, true),
		userA:  issue("usr_editor_a", []string{f21WSA}, false),
		adminB: issue("usr_admin_b", []string{f21WSB}, true),
	}
	// Seed cross-workspace resources in ws_alpha.
	f.fake.orgConns["conn_active"] = F21OrgConnection{
		ID: "conn_active", TenantID: "tenant_1", Provider: "github",
		DisplayName: "GitHub Org", AuthKind: "api_key", SecretRef: "vault:github/token",
		Status: "active", CreatedBy: "usr_admin_a",
	}
	f.fake.tables[f21WSA+"/contacts"] = F21Table{
		ID: "wtbl_contacts", WorkspaceID: f21WSA, Slug: "contacts",
		DisplayName: "Contacts", SchemaVersion: 1,
		Fields: []F21Field{{ID: "wfld_1", TableID: "wtbl_contacts", Name: "email", FieldType: "text"}},
	}
	f.fake.records["wrec_a1"] = F21Record{ID: "wrec_a1", WorkspaceID: f21WSA, TableID: "wtbl_contacts", Data: map[string]any{"email": "a@example.com"}}
	f.fake.snapshots["wbsnap_a1"] = F21Snapshot{ID: "wbsnap_a1", WorkspaceID: f21WSA, Name: "before-import", Kind: "manual", TableCount: 1, RecordCount: 1}
	f.fake.findings["sfind_a1"] = F21Finding{
		ID: "sfind_a1", ScanID: "sscan_a1", WorkspaceID: f21WSA,
		Severity: "high", RuleID: "R34", Title: "unsafe eval", Status: "open",
	}
	f.fake.scans["sscan_a1"] = F21Scan{ID: "sscan_a1", WorkspaceID: f21WSA, Status: "completed", StartedBy: "usr_admin_a"}
	f.fake.webhooks["owh_a1"] = F21OutboundWebhook{
		ID: "owh_a1", WorkspaceID: f21WSA, TargetURL: "https://hooks.example.com/a",
		EventTypes: []string{"db.record.updated"}, SecretRef: "vault:hook/signing", Enabled: true,
	}
	return f
}

func f21Do(f *f21Fixture, method, target, token string, body any) (int, []byte) {
	var raw []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			raw = []byte(v)
		default:
			raw, _ = json.Marshal(body)
		}
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if len(raw) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.app.Test(req)
	if err != nil {
		panic(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out := new(bytes.Buffer)
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.Bytes()
}

func f21Error(t *testing.T, body []byte) string {
	t.Helper()
	var m struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &m)
	return m.Error
}

func TestF21RoutesAnonymous401AndCrossWorkspace404(t *testing.T) {
	f := newF21Fixture(t)
	targets := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/org/connections"},
		{http.MethodPost, "/api/v1/org/connections"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/connections"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/connections"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/tables"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/import"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records"},
		{http.MethodPatch, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records"},
		{http.MethodDelete, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/fields/wfld_1/test-sample"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/db-snapshots"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/db-snapshots"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/db-snapshots/wbsnap_a1/restore"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/clone"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks"},
		{http.MethodDelete, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/security-scans"},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/security-scans/sscan_a1"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/findings/sfind_a1/fix"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/findings/sfind_a1/ignore"},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/findings/sfind_a1/reopen"},
		{http.MethodGet, "/preview/art_1/index.html"},
	}
	for _, tg := range targets {
		status, _ := f21Do(f, tg.method, tg.path, "", nil)
		if status != http.StatusUnauthorized {
			t.Errorf("anon %s %s = %d, want 401", tg.method, tg.path, status)
		}
	}
	// Cross-workspace (principal only in ws_beta) -> 404, never 403/200 (R1, §7).
	cross := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/connections", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/connections", map[string]any{"connection_id": "conn_active", "alias": "gh"}},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/tables", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables", map[string]any{"slug": "x"}},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/import", map[string]any{"rows": []map[string]any{{"a": 1}}}},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records", map[string]any{"data": map[string]any{"a": 1}}},
		{http.MethodPatch, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records", map[string]any{"record_id": "wrec_a1", "data": map[string]any{"a": 1}}},
		{http.MethodDelete, "/api/v1/workspaces/" + f21WSA + "/tables/contacts/records", map[string]any{"record_id": "wrec_a1"}},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/fields/wfld_1/test-sample", map[string]any{}},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/db-snapshots", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/db-snapshots/wbsnap_a1/restore", map[string]any{"preview": true}},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/clone", map[string]any{}},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks", map[string]any{"target_url": "https://hooks.example.com/x", "event_types": []string{"db.record.updated"}}},
		{http.MethodDelete, "/api/v1/workspaces/" + f21WSA + "/outbound-webhooks?id=owh_a1", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/security-scans", map[string]any{}},
		{http.MethodGet, "/api/v1/workspaces/" + f21WSA + "/security-scans/sscan_a1", nil},
		{http.MethodPost, "/api/v1/workspaces/" + f21WSA + "/findings/sfind_a1/ignore", map[string]any{"reason": "accepted"}},
	}
	for _, tg := range cross {
		status, body := f21Do(f, tg.method, tg.path, f.adminB, tg.body)
		if status != http.StatusNotFound {
			t.Errorf("cross %s %s = %d body=%s, want 404", tg.method, tg.path, status, body)
		}
	}
	// Non-admin may not bind org connections (403).
	status, body := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/connections",
		f.userA, map[string]any{"connection_id": "conn_active", "alias": "gh"})
	if status != http.StatusForbidden || f21Error(t, body) != "admin_required" {
		t.Errorf("non-admin bind = %d %s, want 403 admin_required", status, body)
	}
	// Body workspace_id pointing at another workspace -> 404 even for admin.
	status, _ = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/connections",
		f.adminA, map[string]any{"workspace_id": f21WSB, "connection_id": "conn_active", "alias": "gh"})
	if status != http.StatusNotFound {
		t.Errorf("bind to other workspace = %d, want 404", status)
	}
}

func TestF21DTOAllowlistNeverLeaksSecrets(t *testing.T) {
	f := newF21Fixture(t)
	status, body := f21Do(f, http.MethodGet, "/api/v1/org/connections", f.adminA, nil)
	if status != http.StatusOK {
		t.Fatalf("org connections = %d %s", status, body)
	}
	for _, bad := range []string{"vault:github/token", "secret_ref", "secret_value"} {
		if bytes.Contains(body, []byte(bad)) {
			t.Errorf("org connections leaked %q: %s", bad, body)
		}
	}
	status, body = f21Do(f, http.MethodPost, "/api/v1/org/connections", f.adminA, map[string]any{
		"provider": "slack", "display_name": "Slack", "auth_kind": "api_key", "secret_ref": "vault:slack/very-secret",
	})
	if status != http.StatusCreated {
		t.Fatalf("create org connection = %d %s", status, body)
	}
	if bytes.Contains(body, []byte("vault:slack/very-secret")) || bytes.Contains(body, []byte("secret_ref")) {
		t.Errorf("create org connection leaked secret: %s", body)
	}
	status, body = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/connections",
		f.adminA, map[string]any{"connection_id": "conn_active", "alias": "gh"})
	if status != http.StatusCreated {
		t.Fatalf("bind = %d %s", status, body)
	}
	status, body = f21Do(f, http.MethodGet, "/api/v1/workspaces/"+f21WSA+"/connections", f.adminA, nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("secret_ref")) || bytes.Contains(body, []byte("vault:")) {
		t.Errorf("workspace connections leaked secret: %d %s", status, body)
	}
	status, body = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/outbound-webhooks", f.adminA, map[string]any{
		"target_url": "https://hooks.example.com/new", "event_types": []string{"db.record.updated"},
		"secret_ref": "vault:webhook/signing-key",
	})
	if status != http.StatusCreated {
		t.Fatalf("webhook create = %d %s", status, body)
	}
	if bytes.Contains(body, []byte("vault:webhook/signing-key")) || bytes.Contains(body, []byte("secret_ref")) {
		t.Errorf("webhook response leaked secret_ref: %s", body)
	}
	status, body = f21Do(f, http.MethodGet, "/api/v1/workspaces/"+f21WSA+"/outbound-webhooks", f.adminA, nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("vault:hook/signing")) || bytes.Contains(body, []byte("secret_ref")) {
		t.Errorf("webhook list leaked secret_ref: %d %s", status, body)
	}
	// Snapshot DTO must not expose internal storage_key.
	status, body = f21Do(f, http.MethodGet, "/api/v1/workspaces/"+f21WSA+"/db-snapshots", f.adminA, nil)
	if status != http.StatusOK || bytes.Contains(body, []byte("storage_key")) {
		t.Errorf("snapshot list leaked storage_key: %d %s", status, body)
	}
}

func TestF21SSRFGuard422(t *testing.T) {
	f := newF21Fixture(t)
	blocked := []string{
		"http://hooks.example.com/x",
		"https://127.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.7/hook",
		"https://localhost/hook",
		"https://metadata.google.internal/hook",
		"https://[::1]/hook",
		"https://private.example.com/hook",
	}
	for _, u := range blocked {
		status, body := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/outbound-webhooks",
			f.adminA, map[string]any{"target_url": u, "event_types": []string{"db.record.updated"}})
		if status != http.StatusUnprocessableEntity || f21Error(t, body) != "ssrf_blocked" {
			t.Errorf("SSRF %q = %d %s, want 422 ssrf_blocked", u, status, body)
		}
	}
	status, _ := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/outbound-webhooks",
		f.adminA, map[string]any{"target_url": "https://hooks.example.com/ok", "event_types": []string{"db.record.updated"}})
	if status != http.StatusCreated {
		t.Errorf("allowed public https = %d, want 201", status)
	}
}

func TestF21FindingsReasonRequiredAndAudit(t *testing.T) {
	f := newF21Fixture(t)
	for _, body := range []any{map[string]any{}, map[string]any{"reason": "   "}} {
		status, resp := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/findings/sfind_a1/ignore", f.adminA, body)
		if status != http.StatusBadRequest || f21Error(t, resp) != "reason_required" {
			t.Errorf("ignore without reason = %d %s, want 400 reason_required", status, resp)
		}
	}
	if f.fake.findings["sfind_a1"].Status != "open" {
		t.Fatal("finding status changed despite missing reason")
	}
	status, resp := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/findings/sfind_a1/ignore",
		f.adminA, map[string]any{"reason": "accepted risk, see ticket"})
	if status != http.StatusOK || !strings.Contains(string(resp), "ignored") {
		t.Fatalf("ignore = %d %s", status, resp)
	}
	status, resp = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/findings/sfind_a1/fix", f.adminA, nil)
	if status != http.StatusOK || !strings.Contains(string(resp), "wi_") {
		t.Fatalf("fix = %d %s", status, resp)
	}
	status, _ = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/findings/sfind_a1/reopen", f.adminA, nil)
	if status != http.StatusOK {
		t.Fatalf("reopen = %d", status)
	}
	found := map[string]bool{}
	for _, ev := range f.ledger.events {
		found[ev.Action] = true
	}
	for _, action := range []string{"security.finding.ignored", "security.finding.fix_requested", "security.finding.reopened"} {
		if !found[action] {
			t.Errorf("missing audit event %q", action)
		}
	}
}

func TestF21SampleLimitRestoreSafetyCloneAndPreview(t *testing.T) {
	f := newF21Fixture(t)
	// Test-sample cap <= 5.
	status, body := f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/fields/wfld_1/test-sample",
		f.adminA, map[string]any{"record_ids": []string{"1", "2", "3", "4", "5", "6"}})
	if status != http.StatusUnprocessableEntity || f21Error(t, body) != "sample_limit_exceeded" {
		t.Errorf("test-sample 6 records = %d %s, want 422", status, body)
	}
	status, _ = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/fields/wfld_1/test-sample",
		f.adminA, map[string]any{"record_ids": []string{"1", "2", "3"}})
	if status != http.StatusOK {
		t.Errorf("test-sample 3 records = %d", status)
	}
	// Restore preview must not create safety snapshot; real restore must.
	status, body = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/db-snapshots/wbsnap_a1/restore",
		f.adminA, map[string]any{"preview": true})
	if status != http.StatusOK || !strings.Contains(string(body), `"preview":true`) || len(f.fake.restores) != 1 {
		t.Fatalf("restore preview = %d %s", status, body)
	}
	status, body = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/db-snapshots/wbsnap_a1/restore",
		f.adminA, map[string]any{"preview": false})
	if status != http.StatusOK || !strings.Contains(string(body), `"safety_snapshot_id":"wbsnap_`) || len(f.fake.restores) != 2 {
		t.Fatalf("restore = %d %s", status, body)
	}
	safetyFound := false
	for _, s := range f.fake.snapshots {
		if s.Kind == "pre_restore_safety" {
			safetyFound = true
		}
	}
	if !safetyFound {
		t.Error("missing pre_restore_safety snapshot")
	}
	// Clone keeps automation unpublished.
	status, body = f21Do(f, http.MethodPost, "/api/v1/workspaces/"+f21WSA+"/clone",
		f.adminA, map[string]any{"copy_records": true, "copy_history": false})
	if status != http.StatusCreated || !strings.Contains(string(body), `"automation_status":"unpublished"`) {
		t.Errorf("clone = %d %s", status, body)
	}

	// Preview proxy: private scope only creator/admin, registered tunnel only, nosniff.
	f.fake.tunnels["tun_1"] = true
	f.fake.artifacts["art_private"] = F21PreviewArtifact{ID: "art_private", WorkspaceID: f21WSA, CreatorID: "usr_admin_a", Scope: "private", TunnelID: "tun_1"}
	f.fake.artifacts["art_team"] = F21PreviewArtifact{ID: "art_team", WorkspaceID: f21WSA, CreatorID: "usr_admin_a", Scope: "team", TunnelID: "tun_1"}
	f.fake.artifacts["art_public"] = F21PreviewArtifact{ID: "art_public", WorkspaceID: f21WSA, Scope: "public", Published: true, TunnelID: "tun_1"}
	f.fake.artifacts["art_unpub"] = F21PreviewArtifact{ID: "art_unpub", WorkspaceID: f21WSA, Scope: "public", TunnelID: "tun_1"}
	f.fake.artifacts["art_notun"] = F21PreviewArtifact{ID: "art_notun", WorkspaceID: f21WSA, Scope: "team", TunnelID: "tun_missing"}

	status, _ = f21Do(f, http.MethodGet, "/preview/art_private/index.html", f.userA, nil)
	if status != http.StatusForbidden {
		t.Errorf("private preview as non-creator = %d, want 403", status)
	}
	status, _ = f21Do(f, http.MethodGet, "/preview/art_team/index.html", f.adminB, nil)
	if status != http.StatusNotFound {
		t.Errorf("team preview cross-workspace = %d, want 404", status)
	}
	status, _ = f21Do(f, http.MethodGet, "/preview/art_public/index.html", f.adminB, nil)
	if status != http.StatusOK {
		t.Errorf("published public preview = %d, want 200", status)
	}
	status, _ = f21Do(f, http.MethodGet, "/preview/art_unpub/index.html", f.adminB, nil)
	if status != http.StatusForbidden {
		t.Errorf("unpublished public preview = %d, want 403", status)
	}
	status, _ = f21Do(f, http.MethodGet, "/preview/art_notun/index.html", f.adminA, nil)
	if status != http.StatusNotFound {
		t.Errorf("unregistered tunnel = %d, want 404", status)
	}
	req := httptest.NewRequest(http.MethodGet, "/preview/art_team/app.js", nil)
	req.Header.Set("Authorization", "Bearer "+f.userA)
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("preview headers status=%d nosniff=%q", resp.StatusCode, resp.Header.Get("X-Content-Type-Options"))
	}
}

func TestF21MCPToolsPolicyAndWorkspaceFromPrincipal(t *testing.T) {
	f := newF21Fixture(t)
	approvals := &f21ApprovalStore{}
	policy := &approval.PolicyConfig{Rules: []approval.PermissionRule{
		{Tool: "aegis_ws_table_list", Decision: approval.DecisionAllow},
		{Tool: "aegis_ws_record_upsert", Decision: approval.DecisionDeny},
		// aegis_ws_record_query falls through to fail-closed ask.
	}}
	gate := NewPolicyGate(policy, approvals, f.ledger, nil)
	reg := NewMCPRegistry()
	RegisterF21MCPTools(reg, f.deps)
	RegisterMCPToolRoutesWithPolicy(f.app, f.idp, reg, gate)

	names := map[string]bool{}
	for _, tool := range reg.ToolsList() {
		names[tool.Name] = true
	}
	for _, want := range []string{"aegis_ws_table_list", "aegis_ws_record_query", "aegis_ws_record_upsert"} {
		if !names[want] {
			t.Errorf("missing MCP tool %q", want)
		}
	}

	// Anonymous MCP -> 401.
	status, _ := f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_table_list", "", map[string]any{})
	if status != http.StatusUnauthorized {
		t.Errorf("anon MCP = %d, want 401", status)
	}
	// Policy allow: workspace is taken from principal, NOT from args.
	status, body := f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_table_list", f.userA, map[string]any{})
	if status != http.StatusOK || !strings.Contains(string(body), f21WSA) || strings.Contains(string(body), f21WSB) {
		t.Errorf("table_list = %d %s, want principal workspace only", status, body)
	}
	// Passing a foreign workspace_id in args is rejected by sanitizeMCPArgs (404).
	status, _ = f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_table_list", f.userA,
		map[string]any{"workspace_id": f21WSB})
	if status != http.StatusNotFound {
		t.Errorf("table_list foreign workspace arg = %d, want 404", status)
	}
	// Cross-workspace workspace_id in args -> sanitizeMCPArgs 404.
	status, _ = f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_record_query", f.userA,
		map[string]any{"workspace_id": f21WSB, "table_slug": "contacts"})
	if status != http.StatusNotFound {
		t.Errorf("cross-workspace MCP arg = %d, want 404", status)
	}
	// Policy deny -> 403.
	status, body = f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_record_upsert", f.userA,
		map[string]any{"table_slug": "contacts", "data": map[string]any{"a": 1}})
	if status != http.StatusForbidden || f21Error(t, body) != "policy_deny" {
		t.Errorf("policy deny = %d %s, want 403 policy_deny", status, body)
	}
	// Policy ask -> 202 with pending approval.
	status, body = f21Do(f, http.MethodPost, "/mcp/tools/aegis_ws_record_query", f.userA,
		map[string]any{"table_slug": "contacts"})
	if status != http.StatusAccepted || len(approvals.created) == 0 {
		t.Errorf("policy ask = %d %s, want 202", status, body)
	}

	// Direct dispatch error mapping: -32602 / 404 / 403.
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{
		ID: "usr_editor_a", Kind: auth.KindHuman, Workspaces: []string{f21WSA},
	})
	_, err := reg.Dispatch(ctx, "aegis_ws_record_query", json.RawMessage(`{}`))
	if err == nil || err.Error() != "-32602: invalid params" {
		t.Errorf("invalid params = %v, want -32602", err)
	}
	_, err = reg.Dispatch(ctx, "aegis_ws_record_query", json.RawMessage(`{"table_slug":"missing"}`))
	if err != errMCPNotFound {
		t.Errorf("missing table = %v, want not_found", err)
	}
	f.fake.tables[f21WSA+"/locked"] = F21Table{
		ID: "wtbl_locked", WorkspaceID: f21WSA, Slug: "locked",
		AccessPolicy: map[string]any{"mcp": false},
	}
	_, err = reg.Dispatch(ctx, "aegis_ws_record_query", json.RawMessage(`{"table_slug":"locked"}`))
	var ge *definition.GitError
	if !errors.As(err, &ge) || ge.HTTPStatus != http.StatusForbidden {
		t.Errorf("locked table error = %v, want 403 forbidden", err)
	}
}
