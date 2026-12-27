// tests/integration/factory_definition_authz_test.go — enforces load-bearing rule R17.
//
// R17: apply / rollback / sync of a factory definition accepts only a human
// principal; an agent cannot self-apply a definition (design D5/D7, §8, §11).
//
// The file also carries the shared in-memory fakes used by the R16 immutability
// test (same Go package): fakeFactoryStore, fakeTx and the HTTP helpers.
//
// No build tag on purpose: this suite must run in the default `go test` pass,
// not only behind the optional `integration` tag.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	fxWorkspaceA = "ws-acme"
	fxWorkspaceB = "ws-other"

	// fxFactoryID / fxDefinitionID are syntactically valid IDs (Crockford Base32,
	// 26 chars) so the store and the routes accept them.
	fxFactoryID    = "fac_0123456789ABCDEFGHJKMNPQRS"
	fxDefinitionID = "fdef_0123456789ABCDEFGHJKMNPQRS"

	// fxFixtureRoot is the QA fixture tree of the F15 validator, relative to this
	// package directory.
	fxFixtureRoot = "../../internal/factory/definition/testdata"
)

// ---- in-memory fakes ----------------------------------------------------

// fakeFactoryStore implements router.FactoryStore fully in memory and counts
// every mutating call so a test can prove that a read-only endpoint did not
// write anything.
type fakeFactoryStore struct {
	mu         sync.Mutex
	factories  map[string]definition.Factory
	snapshots  map[string]definition.Snapshot
	active     map[string]string
	seq        map[string]int64
	writes     int
	createFC   int
	createDef  int
	listedWS   [][]string
	syncWrites int
}

func newFakeFactoryStore() *fakeFactoryStore {
	return &fakeFactoryStore{
		factories: map[string]definition.Factory{},
		snapshots: map[string]definition.Snapshot{},
		active:    map[string]string{},
		seq:       map[string]int64{},
	}
}

func (s *fakeFactoryStore) seed(f definition.Factory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.factories[f.ID] = f
}

func (s *fakeFactoryStore) Snapshot(_ context.Context, fdefID string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.snapshots[fdefID]
	if !ok {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return snap, nil
}

func (s *fakeFactoryStore) GetFactory(_ context.Context, factoryID string) (definition.Factory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	return f, nil
}

func (s *fakeFactoryStore) ListFactories(_ context.Context, workspaceIDs []string, _ string, limit int) ([]definition.Factory, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listedWS = append(s.listedWS, append([]string(nil), workspaceIDs...))
	out := []definition.Factory{}
	ids := make([]string, 0, len(s.factories))
	for id := range s.factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		f := s.factories[id]
		for _, w := range workspaceIDs {
			if f.WorkspaceID == w {
				out = append(out, f)
				break
			}
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, "", nil
}

func (s *fakeFactoryStore) ListDefinitions(_ context.Context, factoryID, _ string, limit int, includeFiles bool) ([]definition.Snapshot, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []definition.Snapshot{}
	ids := make([]string, 0, len(s.snapshots))
	for id := range s.snapshots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		snap := s.snapshots[id]
		if snap.FactoryID != factoryID {
			continue
		}
		if !includeFiles {
			snap.Files = nil
		}
		out = append(out, snap)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, "", nil
}

func (s *fakeFactoryStore) CreateFactory(_ context.Context, in definition.CreateFactoryInput) (definition.Factory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createFC++
	s.writes++
	id := in.ID
	if id == "" {
		gen, err := definition.NewFactoryID()
		if err != nil {
			return definition.Factory{}, err
		}
		id = gen
	}
	now := time.Now().UTC()
	f := definition.Factory{
		ID: id, WorkspaceID: in.WorkspaceID, Name: in.Name, Alias: in.Alias,
		Description: in.Description, Source: in.Source, SyncMode: in.SyncMode,
		GitRepo: in.GitRepo, GitRef: in.GitRef, GitPath: in.GitPath,
		CreatedBy: in.CreatedBy, CreatedAt: now, UpdatedAt: now,
	}
	s.factories[f.ID] = f
	return f, nil
}

// BeginTx returns a no-op transaction: the fake store never talks to a
// database, but the routes need a non-nil pgx.Tx to commit.
func (s *fakeFactoryStore) BeginTx(_ context.Context) (pgx.Tx, error) {
	return &fakeTx{}, nil
}

func (s *fakeFactoryStore) CreateDefinition(_ context.Context, _ pgx.Tx, snap definition.Snapshot, _, _ string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createDef++
	s.writes++
	if snap.ID == "" {
		gen, err := definition.NewDefinitionID()
		if err != nil {
			return definition.Snapshot{}, err
		}
		snap.ID = gen
	}
	s.seq[snap.FactoryID]++
	snap.Seq = s.seq[snap.FactoryID]
	if snap.AppliedAt.IsZero() {
		snap.AppliedAt = time.Now().UTC()
	}
	s.snapshots[snap.ID] = snap
	return snap, nil
}

// SetActiveDefinition applies the compare-and-set rule: a wrong
// expected_active_id is a conflict. It also moves the active pointer of the
// factory, like the Postgres store does.
func (s *fakeFactoryStore) SetActiveDefinition(_ context.Context, _ pgx.Tx, factoryID, fdefID, expectedActiveID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if expectedActiveID != "" && s.active[factoryID] != expectedActiveID {
		return definition.ErrConflict
	}
	snap, ok := s.snapshots[fdefID]
	if !ok || snap.FactoryID != factoryID {
		return definition.ErrNotFound
	}
	s.active[factoryID] = fdefID
	f := s.factories[factoryID]
	f.DefinitionID = fdefID
	f.UpdatedAt = time.Now().UTC()
	s.factories[factoryID] = f
	return nil
}

func (s *fakeFactoryStore) UpdateSyncState(_ context.Context, _ string, _ definition.SyncStateUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncWrites++
	s.writes++
	return nil
}

// writeCount reports how many mutating store calls happened.
func (s *fakeFactoryStore) writeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes
}

// fakeTx is a no-op pgx.Tx. The in-memory store ignores it; the routes only
// call Commit and Rollback on it.
type fakeTx struct{}

func (t *fakeTx) Begin(_ context.Context) (pgx.Tx, error) { return &fakeTx{}, nil }
func (t *fakeTx) Commit(_ context.Context) error          { return nil }
func (t *fakeTx) Rollback(_ context.Context) error        { return nil }
func (t *fakeTx) CopyFrom(_ context.Context, _ pgx.Identifier, _ []string, _ pgx.CopyFromSource) (int64, error) {
	return 0, nil
}
func (t *fakeTx) SendBatch(_ context.Context, _ *pgx.Batch) pgx.BatchResults { return nil }
func (t *fakeTx) LargeObjects() pgx.LargeObjects                             { return pgx.LargeObjects{} }
func (t *fakeTx) Prepare(_ context.Context, _, _ string) (*pgconn.StatementDescription, error) {
	return nil, nil
}
func (t *fakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (t *fakeTx) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, fmt.Errorf("fakeTx: query not supported")
}
func (t *fakeTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return nil
}
func (t *fakeTx) Conn() *pgx.Conn { return nil }

// ---- HTTP helpers -------------------------------------------------------

// fxFile is one file of a factory definition, as the REST API accepts it.
type fxFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// newFactoryApp wires the 7 F15 REST routes and the 2 MCP tools on a fresh
// Fiber app with the mock identity provider and a no-op audit ledger.
func newFactoryApp(t *testing.T, store router.FactoryStore) (*fiber.App, *auth.MockProvider) {
	t.Helper()
	idp := auth.NewMockProvider([]byte("f15-test-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	router.RegisterFactoryRoutes(router.NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, store, nil)
	reg := router.NewMCPRegistry()
	router.RegisterFactoryMCPTools(reg, store, nil)
	router.RegisterMCPToolRoutes(app, idp, reg)
	return app, idp
}

// fxToken issues a signed bearer token for the principal.
func fxToken(t *testing.T, idp *auth.MockProvider, p auth.Principal) string {
	t.Helper()
	tok, err := idp.Issue(p)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

// fxHuman / fxAgent build the two principals used by the suite.
func fxHuman(workspaces ...string) auth.Principal {
	return auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: workspaces}
}

func fxAgent(workspaces ...string) auth.Principal {
	return auth.Principal{
		ID:         "agt_007",
		Kind:       auth.KindAgent,
		Workspaces: workspaces,
		Flags:      []string{authz.ScopeFactoryRead, authz.ScopeFactoryWrite},
	}
}

// fxDo performs a request and returns the status and the raw body.
func fxDo(t *testing.T, app *fiber.App, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

// fxErrorCode extracts the {"error": "..."} code of a REST error body.
func fxErrorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var out struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ""
	}
	return out.Error
}

// fxStripUntrusted removes the MCP untrusted-output wrapper.
func fxStripUntrusted(raw []byte) []byte {
	s := string(raw)
	s = strings.TrimPrefix(s, "<aegis-untrusted-output>\n")
	s = strings.TrimSuffix(s, "\n</aegis-untrusted-output>")
	return []byte(s)
}

// fxFixtureFiles reads a QA fixture tree into the REST file list.
func fxFixtureFiles(t *testing.T, rel string) []fxFile {
	t.Helper()
	root := filepath.Join(fxFixtureRoot, filepath.FromSlash(rel))
	var out []fxFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() == "expected.json" {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		out = append(out, fxFile{Path: filepath.ToSlash(rel), Content: string(data)})
		return nil
	})
	if err != nil {
		t.Fatalf("read fixture %s: %v", root, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ---- R17: the routes and the MCP surface --------------------------------
// TestFactoryRoutesRequireBearer proves every F15 endpoint is behind the
// bearer gate (R1).
func TestFactoryRoutesRequireBearer(t *testing.T) {
	store := newFakeFactoryStore()
	app, _ := newFactoryApp(t, store)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/factories"},
		{http.MethodPost, "/api/v1/factories"},
		{http.MethodGet, "/api/v1/factories/" + fxFactoryID},
		{http.MethodGet, "/api/v1/factories/" + fxFactoryID + "/definitions"},
		{http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/validate"},
		{http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/apply"},
		{http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/sync"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			status, body := fxDo(t, app, tc.method, tc.path, "", map[string]any{})
			if status != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401 (body=%s)", status, string(body))
			}
		})
	}
}

// TestFactoryRoutesAgentCannotMutate is the core of R17: an agent bearer
// must not be able to create, apply or sync a definition.
func TestFactoryRoutesAgentCannotMutate(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxAgent(fxWorkspaceA))

	cases := []struct {
		name   string
		method string
		path   string
		body   map[string]any
	}{
		{"create", http.MethodPost, "/api/v1/factories", map[string]any{
			"workspace_id": fxWorkspaceA, "name": "Demo", "alias": "demo", "source": "managed"}},
		{"apply", http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/apply", map[string]any{
			"source": "managed", "files": []fxFile{}}},
		{"sync", http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/sync", map[string]any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := fxDo(t, app, tc.method, tc.path, token, tc.body)
			if status != http.StatusForbidden {
				t.Errorf("R17 violated: an agent bearer must be rejected with 403 agent_cannot_apply before any factory logic runs; got %d (body=%s)", status, string(body))
			}
			if code := fxErrorCode(t, body); code != "agent_cannot_apply" {
				t.Errorf("R17 violated: error code = %q, want agent_cannot_apply (body=%s)", code, string(body))
			}
		})
	}

	if writes := store.writeCount(); writes != 0 {
		t.Errorf("agent mutations wrote %d time(s); R17 forbids agent self-apply", writes)
	}
}

// TestFactoryRoutesCrossWorkspaceIsNotFound proves a principal without
// workspace access cannot even learn that a factory exists (design §8).
func TestFactoryRoutesCrossWorkspaceIsNotFound(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxHuman(fxWorkspaceB))

	cases := []struct {
		name   string
		method string
		path   string
		body   map[string]any
	}{
		{"get", http.MethodGet, "/api/v1/factories/" + fxFactoryID, nil},
		{"definitions", http.MethodGet, "/api/v1/factories/" + fxFactoryID + "/definitions", nil},
		{"validate", http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/validate", map[string]any{
			"source": "files", "files": []fxFile{}}},
		{"apply", http.MethodPost, "/api/v1/factories/" + fxFactoryID + "/definitions/apply", map[string]any{
			"source": "managed", "files": []fxFile{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := fxDo(t, app, tc.method, tc.path, token, tc.body)
			if status != http.StatusNotFound {
				t.Errorf("design §8 violated: a principal without workspace access must get 404 factory_not_found; got %d (body=%s)", status, string(body))
			}
			if code := fxErrorCode(t, body); code != "factory_not_found" {
				t.Errorf("design §8 violated: error code = %q, want factory_not_found and no factory payload (body=%s)", code, string(body))
			}
		})
	}

	if writes := store.writeCount(); writes != 0 {
		t.Errorf("cross-workspace requests wrote %d time(s)", writes)
	}
}

// TestFactoryRoutesValidateIsReadOnly proves the validate endpoint works
// for an agent bearer and writes nothing (design §8: validate is read-only).
func TestFactoryRoutesValidateIsReadOnly(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxAgent(fxWorkspaceA))

	files := fxFixtureFiles(t, "valid/minimal")
	if len(files) == 0 {
		t.Fatal("fixture valid/minimal is empty")
	}
	status, body := fxDo(t, app, http.MethodPost,
		"/api/v1/factories/"+fxFactoryID+"/definitions/validate", token,
		map[string]any{"source": "files", "files": files})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", status, string(body))
	}

	var report struct {
		OK               bool   `json:"ok"`
		SHA256           string `json:"sha256"`
		SchemaVersion    string `json:"schema_version"`
		ValidatorVersion string `json:"validator_version"`
		Diagnostics      []any  `json:"diagnostics"`
	}
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode report: %v (body=%s)", err, string(body))
	}
	if !report.OK {
		t.Errorf("ok = false, want true (body=%s)", string(body))
	}
	if report.SHA256 == "" {
		t.Error("sha256 is empty")
	}
	if report.ValidatorVersion != definition.ValidatorVersion {
		t.Errorf("validator_version = %q, want %q", report.ValidatorVersion, definition.ValidatorVersion)
	}
	if len(report.Diagnostics) != 0 {
		t.Errorf("expected no diagnostics for the minimal fixture, got %v", report.Diagnostics)
	}

	if writes := store.writeCount(); writes != 0 {
		t.Errorf("validate wrote %d time(s); the endpoint must stay read-only", writes)
	}
}

// TestFactoryRoutesHumanApplyIsAllowed is the positive half of R17: a human
// principal may apply a definition, and re-applying the same content is a
// no-op that creates no second snapshot.
func TestFactoryRoutesHumanApplyIsAllowed(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxHuman(fxWorkspaceA))

	files := fxFixtureFiles(t, "valid/minimal")
	body := map[string]any{"source": "managed", "files": files}

	status, raw := fxDo(t, app, http.MethodPost,
		"/api/v1/factories/"+fxFactoryID+"/definitions/apply", token, body)
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body=%s)", status, string(raw))
	}
	var applied struct {
		Applied      bool   `json:"applied"`
		DefinitionID string `json:"definition_id"`
		SHA256       string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &applied); err != nil {
		t.Fatalf("decode apply response: %v (body=%s)", err, string(raw))
	}
	if !applied.Applied || applied.DefinitionID == "" {
		t.Errorf("apply response = %s, want applied=true with a definition id", string(raw))
	}

	// Same content again -> no-op, no second snapshot.
	status, raw = fxDo(t, app, http.MethodPost,
		"/api/v1/factories/"+fxFactoryID+"/definitions/apply", token, body)
	if status != http.StatusOK {
		t.Fatalf("second apply status = %d, want 200 no-op (body=%s)", status, string(raw))
	}
	var noop struct {
		Applied bool `json:"applied"`
	}
	if err := json.Unmarshal(raw, &noop); err != nil {
		t.Fatalf("decode no-op response: %v", err)
	}
	if noop.Applied {
		t.Errorf("re-applying the same content created a second snapshot (body=%s)", string(raw))
	}

	store.mu.Lock()
	created := store.createDef
	store.mu.Unlock()
	if created != 1 {
		t.Errorf("created %d snapshot(s), want exactly 1", created)
	}
}

// TestFactoryMCPToolSurface proves the MCP surface exposes the 2 read-only
// F15 tools and no mutation tool at all (design §9, D5).
func TestFactoryMCPToolSurface(t *testing.T) {
	store := newFakeFactoryStore()
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxHuman(fxWorkspaceA))

	status, raw := fxDo(t, app, http.MethodGet, "/mcp/tools", token, nil)
	if status != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200 (body=%s)", status, string(raw))
	}
	var doc struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode tools/list: %v (body=%s)", err, string(raw))
	}

	names := map[string]bool{}
	for _, tool := range doc.Tools {
		names[tool.Name] = true
	}
	if !names["aegis_factory_list"] {
		t.Error("tools/list has no aegis_factory_list")
	}
	if !names["aegis_factory_validate"] {
		t.Error("tools/list has no aegis_factory_validate")
	}
	for _, tool := range doc.Tools {
		lower := strings.ToLower(tool.Name)
		for _, forbidden := range []string{"apply", "rollback", "sync", "create", "delete"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("tools/list exposes the mutation tool %q", tool.Name)
			}
		}
	}

	// The mutation surface must not be callable at all.
	status, raw = fxDo(t, app, http.MethodPost, "/mcp/tools/aegis_factory_apply", token, map[string]any{})
	if status == http.StatusOK {
		t.Errorf("aegis_factory_apply was dispatched (body=%s)", string(raw))
	}
}

// TestFactoryMCPArgsAreSanitized proves the MCP scope comes from the verified
// bearer and never from the tool arguments (finding F3).
func TestFactoryMCPArgsAreSanitized(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxHuman(fxWorkspaceA))

	// A forged workspace_id outside the bearer scope must not widen the scope.
	status, raw := fxDo(t, app, http.MethodPost, "/mcp/tools/aegis_factory_list", token,
		map[string]any{"workspace_id": fxWorkspaceB, "principal_id": "usr_root"})
	if status != http.StatusNotFound {
		t.Errorf("forged workspace_id: status = %d, want 404 (body=%s)", status, string(raw))
	}

	// A forged principal_id must not change the scope either: the store must
	// still only see the bearer workspace.
	status, raw = fxDo(t, app, http.MethodPost, "/mcp/tools/aegis_factory_list", token,
		map[string]any{"workspace_id": fxWorkspaceA, "principal_id": "usr_root"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", status, string(raw))
	}

	store.mu.Lock()
	listed := len(store.listedWS)
	var last []string
	if listed > 0 {
		last = store.listedWS[listed-1]
	}
	store.mu.Unlock()
	if len(last) != 1 || last[0] != fxWorkspaceA {
		t.Errorf("store was queried with workspaces %v, want [%s]", last, fxWorkspaceA)
	}

	var out struct {
		Items []struct {
			ID          string `json:"id"`
			WorkspaceID string `json:"workspace_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(fxStripUntrusted(raw), &out); err != nil {
		t.Fatalf("decode list result: %v (body=%s)", err, string(raw))
	}
	for _, item := range out.Items {
		if item.WorkspaceID != fxWorkspaceA {
			t.Errorf("list returned factory %s of workspace %q", item.ID, item.WorkspaceID)
		}
	}
}

// TestFactoryMCPValidateIsReadOnly proves the MCP validate tool works and
// writes nothing.
func TestFactoryMCPValidateIsReadOnly(t *testing.T) {
	store := newFakeFactoryStore()
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxAgent(fxWorkspaceA))

	files := fxFixtureFiles(t, "valid/minimal")
	status, raw := fxDo(t, app, http.MethodPost, "/mcp/tools/aegis_factory_validate", token,
		map[string]any{"workspace_id": fxWorkspaceA, "files": files})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", status, string(raw))
	}

	var report struct {
		OK     bool   `json:"ok"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(fxStripUntrusted(raw), &report); err != nil {
		t.Fatalf("decode validate result: %v (body=%s)", err, string(raw))
	}
	if !report.OK {
		t.Errorf("ok = false, want true (body=%s)", string(raw))
	}
	if report.SHA256 == "" {
		t.Error("sha256 is empty")
	}

	if writes := store.writeCount(); writes != 0 {
		t.Errorf("MCP validate wrote %d time(s); it must stay read-only", writes)
	}
}
