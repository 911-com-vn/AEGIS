package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration/pgsource"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type m0FakeTx struct{}

func (m0FakeTx) Begin(context.Context) (pgx.Tx, error) { return m0FakeTx{}, nil }
func (m0FakeTx) Commit(context.Context) error          { return nil }
func (m0FakeTx) Rollback(context.Context) error        { return nil }
func (m0FakeTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, nil
}
func (m0FakeTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (m0FakeTx) LargeObjects() pgx.LargeObjects                        { return pgx.LargeObjects{} }
func (m0FakeTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, nil
}
func (m0FakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (m0FakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (m0FakeTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (m0FakeTx) Conn() *pgx.Conn                                         { return nil }

type m0FakeFactoryStore struct {
	mu        sync.Mutex
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
	seq       map[string]int64
}

func newM0FakeFactoryStore() *m0FakeFactoryStore {
	return &m0FakeFactoryStore{
		factories: map[string]definition.Factory{},
		snapshots: map[string]definition.Snapshot{},
		seq:       map[string]int64{},
	}
}

func (s *m0FakeFactoryStore) Snapshot(_ context.Context, fdefID string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sn, ok := s.snapshots[fdefID]
	if !ok {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return sn, nil
}

func (s *m0FakeFactoryStore) GetFactory(_ context.Context, factoryID string) (definition.Factory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	return f, nil
}

func (s *m0FakeFactoryStore) ListFactories(_ context.Context, workspaceIDs []string, _ string, _ int) ([]definition.Factory, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []definition.Factory{}
	for _, f := range s.factories {
		for _, ws := range workspaceIDs {
			if f.WorkspaceID == ws {
				out = append(out, f)
				break
			}
		}
	}
	return out, "", nil
}

func (s *m0FakeFactoryStore) ListDefinitions(_ context.Context, factoryID, _ string, _ int, _ bool) ([]definition.Snapshot, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []definition.Snapshot{}
	for _, sn := range s.snapshots {
		if sn.FactoryID == factoryID {
			out = append(out, sn)
		}
	}
	return out, "", nil
}

func (s *m0FakeFactoryStore) CreateFactory(_ context.Context, in definition.CreateFactoryInput) (definition.Factory, error) {
	return s.createFactoryLocked(in)
}

func (s *m0FakeFactoryStore) CreateFactoryTx(_ context.Context, _ pgx.Tx, in definition.CreateFactoryInput) (definition.Factory, error) {
	return s.createFactoryLocked(in)
}

func (s *m0FakeFactoryStore) createFactoryLocked(in definition.CreateFactoryInput) (definition.Factory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := in.ID
	if id == "" {
		var err error
		id, err = definition.NewFactoryID()
		if err != nil {
			return definition.Factory{}, err
		}
	}
	now := time.Now().UTC()
	f := definition.Factory{
		ID:          id,
		WorkspaceID: in.WorkspaceID,
		Name:        in.Name,
		Alias:       in.Alias,
		Description: in.Description,
		Source:      in.Source,
		SyncMode:    in.SyncMode,
		GitRepo:     in.GitRepo,
		GitRef:      in.GitRef,
		GitPath:     in.GitPath,
		CreatedBy:   in.CreatedBy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.factories[f.ID] = f
	return f, nil
}

func (s *m0FakeFactoryStore) BeginTx(context.Context) (pgx.Tx, error) { return m0FakeTx{}, nil }

func (s *m0FakeFactoryStore) CreateDefinition(_ context.Context, _ pgx.Tx, snap definition.Snapshot, validatorVersion, message string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.ID == "" {
		id, err := definition.NewDefinitionID()
		if err != nil {
			return definition.Snapshot{}, err
		}
		snap.ID = id
	}
	s.seq[snap.FactoryID]++
	snap.Seq = s.seq[snap.FactoryID]
	snap.ValidatorVersion = validatorVersion
	snap.Message = message
	s.snapshots[snap.ID] = snap
	return snap, nil
}

func (s *m0FakeFactoryStore) SetActiveDefinition(_ context.Context, _ pgx.Tx, factoryID, fdefID, expectedActiveID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.ErrNotFound
	}
	if expectedActiveID != "" && f.DefinitionID != expectedActiveID {
		return definition.ErrConflict
	}
	f.DefinitionID = fdefID
	s.factories[factoryID] = f
	return nil
}

func (s *m0FakeFactoryStore) UpdateSyncState(_ context.Context, factoryID string, update definition.SyncStateUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.ErrNotFound
	}
	f.LastSyncAt = &update.LastSyncAt
	f.LastSyncCommit = update.LastSyncCommit
	f.LastSyncError = update.LastSyncError
	s.factories[factoryID] = f
	return nil
}

type m0FakeGitFetcher struct {
	syncRes definition.GitSyncResult
}

func (g *m0FakeGitFetcher) ValidateGit(context.Context, definition.GitDefinitionRequest) (*definition.GitDefinition, error) {
	return nil, fmt.Errorf("not implemented")
}

func (g *m0FakeGitFetcher) Sync(context.Context, definition.GitSyncRequest) definition.GitSyncResult {
	return g.syncRes
}

type m0MemoryMaterializeStore struct {
	mu           sync.Mutex
	rows         map[string]automation.FactoryAutomation
	upsertCalls  int
	disableCalls int
}

func newM0MemoryMaterializeStore() *m0MemoryMaterializeStore {
	return &m0MemoryMaterializeStore{rows: map[string]automation.FactoryAutomation{}}
}

func (s *m0MemoryMaterializeStore) UpsertAutomation(_ context.Context, row automation.FactoryAutomation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upsertCalls++
	key := fmt.Sprintf("%s\x00%s\x00%d", row.FactoryID, row.Name, row.TriggerIndex)
	s.rows[key] = row
	return nil
}

func (s *m0MemoryMaterializeStore) DisableMissing(_ context.Context, factoryID string, keep []automation.AutomationKey) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disableCalls++
	keepSet := map[string]bool{}
	for _, k := range keep {
		keepSet[fmt.Sprintf("%s\x00%d", k.Name, k.TriggerIndex)] = true
	}
	disabled := 0
	for k, r := range s.rows {
		if r.FactoryID != factoryID || !r.Enabled {
			continue
		}
		if !keepSet[fmt.Sprintf("%s\x00%d", r.Name, r.TriggerIndex)] {
			r.Enabled = false
			s.rows[k] = r
			disabled++
		}
	}
	return disabled, nil
}

func (s *m0MemoryMaterializeStore) byFactory(factoryID string) []automation.FactoryAutomation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []automation.FactoryAutomation{}
	for _, r := range s.rows {
		if r.FactoryID == factoryID {
			out = append(out, r)
		}
	}
	return out
}

func m0Do(t *testing.T, app *fiber.App, method, target string, body []byte, token string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func m0BaseFiles(automationMD string) []definition.File {
	files := []definition.File{
		{
			Path: "factory.yaml",
			Content: `schemaVersion: "0.2.0"
name: Materialize Test Factory
repositories:
  - owner: acme
    name: demo-app
workerDefaults:
  model: claude-sonnet-4-6
`,
		},
		{
			Path: "workers/foreman/worker.md",
			Content: `---
workerRole: foreman
description: Foreman coordinator
---

Coordinate blueprint stages.
`,
		},
	}
	if automationMD != "" {
		files = append(files, definition.File{
			Path:    "automations/nightly/automation.md",
			Content: automationMD,
		})
	}
	return files
}

const m0CronAutomationMD = `---
displayName: Nightly Triage
enabled: true
worker: foreman
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: "0 3 * * *"
---

Summarize open pull requests.
`

const m0DBChangeAutomationMD = `---
displayName: Order Watcher
enabled: true
worker: foreman
triggers:
  - provider: db_change
    event: record_inserted
    filter:
      table: orders
---

Inspect newly inserted order records.
`

func TestMaterializeSnapshotPopulatesWorkspaceAndCreatedBy(t *testing.T) {
	store := newM0MemoryMaterializeStore()
	snap := definition.Snapshot{
		ID:          "fdef_0123456789ABCDEFGHJKMNPQRS",
		FactoryID:   "fac_0123456789ABCDEFGHJKMNPQRS",
		WorkspaceID: "ws_m0",
		AppliedBy:   "usr_alice",
		Files: []definition.File{
			{Path: "automations/nightly/automation.md", Content: m0CronAutomationMD},
			{Path: "automations/orders/automation.md", Content: m0DBChangeAutomationMD},
		},
	}

	n, err := automation.MaterializeSnapshot(context.Background(), store, snap)
	if err != nil {
		t.Fatalf("MaterializeSnapshot: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 materialized rows, got %d", n)
	}
	rows := store.byFactory(snap.FactoryID)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows in store, got %d", len(rows))
	}
	for _, r := range rows {
		if r.WorkspaceID != "ws_m0" {
			t.Fatalf("expected WorkspaceID ws_m0, got %q", r.WorkspaceID)
		}
		if r.CreatedBy != "usr_alice" {
			t.Fatalf("expected CreatedBy usr_alice, got %q", r.CreatedBy)
		}
		if r.DefinitionSnapshotID != snap.ID {
			t.Fatalf("expected snapshot ID %s, got %s", snap.ID, r.DefinitionSnapshotID)
		}
	}

	// Empty AppliedBy falls back to system:factory.
	snap.AppliedBy = ""
	if _, err := automation.MaterializeSnapshot(context.Background(), store, snap); err != nil {
		t.Fatalf("MaterializeSnapshot fallback: %v", err)
	}
	for _, r := range store.byFactory(snap.FactoryID) {
		if r.CreatedBy != "system:factory" {
			t.Fatalf("expected fallback CreatedBy system:factory, got %q", r.CreatedBy)
		}
	}
}

func TestFactoryRoutesWithMaterializer_CreateApplyRollbackSync(t *testing.T) {
	store := newM0FakeFactoryStore()
	git := &m0FakeGitFetcher{}
	matStore := newM0MemoryMaterializeStore()

	idp := auth.NewMockProvider([]byte("m0-test-secret-key-32-bytes!!!!"), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_alice",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_m0"},
		Flags:      []string{"admin"},
	})
	if err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterFactoryRoutesWithMaterializer(api, audit.NoopLedger{}, store, git, NewAutomationMaterializer(matStore))

	// 1. Create managed factory with active snapshot -> materializes automation.
	createPayload, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_m0",
		"name":         "M0 Managed",
		"alias":        "m0-managed",
		"source":       "managed",
		"definition":   map[string]any{"files": m0BaseFiles(m0CronAutomationMD)},
	})
	status, raw := m0Do(t, app, http.MethodPost, "/api/v1/factories", createPayload, tok)
	if status != http.StatusCreated {
		t.Fatalf("create managed: status=%d body=%s", status, raw)
	}
	var createResp struct {
		Factory struct {
			ID string `json:"id"`
		} `json:"factory"`
		Active struct {
			ID string `json:"id"`
		} `json:"active"`
	}
	if err := json.Unmarshal(raw, &createResp); err != nil {
		t.Fatal(err)
	}
	facID := createResp.Factory.ID
	snap1ID := createResp.Active.ID
	if facID == "" || snap1ID == "" {
		t.Fatalf("missing factory/active id: %s", raw)
	}
	rows := matStore.byFactory(facID)
	if len(rows) != 1 || !rows[0].Enabled || rows[0].WorkspaceID != "ws_m0" || rows[0].CreatedBy != "usr_alice" {
		t.Fatalf("expected 1 enabled row after create, got %+v", rows)
	}

	// 2. Apply identical files -> applied:false, materializer NOT invoked again.
	callsBeforeNoop := matStore.upsertCalls
	applyNoopPayload, _ := json.Marshal(map[string]any{
		"source": "managed",
		"files":  m0BaseFiles(m0CronAutomationMD),
	})
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories/"+facID+"/definitions/apply", applyNoopPayload, tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"applied":false`) {
		t.Fatalf("apply noop: status=%d body=%s", status, raw)
	}
	if matStore.upsertCalls != callsBeforeNoop {
		t.Fatalf("expected no materialization on noop apply, upsertCalls=%d -> %d", callsBeforeNoop, matStore.upsertCalls)
	}

	// 3. Apply files removing automation -> old row disabled (not deleted).
	applyEmptyAutoPayload, _ := json.Marshal(map[string]any{
		"source": "managed",
		"files":  m0BaseFiles(""),
	})
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories/"+facID+"/definitions/apply", applyEmptyAutoPayload, tok)
	if status != http.StatusCreated || !strings.Contains(string(raw), `"applied":true`) {
		t.Fatalf("apply empty auto: status=%d body=%s", status, raw)
	}
	rows = matStore.byFactory(facID)
	if len(rows) != 1 || rows[0].Enabled {
		t.Fatalf("expected old automation disabled after removal, got %+v", rows)
	}

	// 4. Rollback to snap1 -> materializer re-enables snap1 automation.
	rollbackPayload, _ := json.Marshal(map[string]any{
		"source":      "rollback",
		"rollback_to": snap1ID,
	})
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories/"+facID+"/definitions/apply", rollbackPayload, tok)
	if status != http.StatusCreated || !strings.Contains(string(raw), `"applied":true`) {
		t.Fatalf("rollback: status=%d body=%s", status, raw)
	}
	rows = matStore.byFactory(facID)
	if len(rows) != 1 || !rows[0].Enabled || rows[0].DefinitionSnapshotID == snap1ID {
		t.Fatalf("expected re-enabled automation pointing to rollback snapshot, got %+v", rows)
	}

	// 5. Git-backed factory with sync_mode=on_merge: unchanged skips materializer, changed+applied materializes.
	createGitPayload, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_m0",
		"name":         "M0 Git",
		"alias":        "m0-git",
		"source":       "git",
		"sync_mode":    "on_merge",
		"git":          map[string]any{"repo": "github.com:acme/demo-app", "ref": "main"},
	})
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories", createGitPayload, tok)
	if status != http.StatusCreated {
		t.Fatalf("create git: status=%d body=%s", status, raw)
	}
	var gitResp struct {
		Factory struct {
			ID string `json:"id"`
		} `json:"factory"`
	}
	_ = json.Unmarshal(raw, &gitResp)
	gitFacID := gitResp.Factory.ID

	git.syncRes = definition.GitSyncResult{
		Status: definition.GitSyncUnchanged,
		Commit: "1111111111111111111111111111111111111111",
	}
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories/"+gitFacID+"/definitions/sync", []byte(`{}`), tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"changed":false`) {
		t.Fatalf("sync unchanged: status=%d body=%s", status, raw)
	}
	if len(matStore.byFactory(gitFacID)) != 0 {
		t.Fatalf("expected 0 automations on unchanged sync")
	}

	gitFiles := m0BaseFiles(m0CronAutomationMD)
	valRes, canonical, _ := factoryValidateDefinition(gitFiles, definition.Options{WorkspaceID: "ws_m0"})
	if !valRes.OK {
		t.Fatalf("unexpected validation failure: %+v", valRes.Diagnostics)
	}
	git.syncRes = definition.GitSyncResult{
		Status:     definition.GitSyncChanged,
		Commit:     "2222222222222222222222222222222222222222",
		Files:      canonical,
		Validation: valRes,
	}
	status, raw = m0Do(t, app, http.MethodPost, "/api/v1/factories/"+gitFacID+"/definitions/sync", []byte(`{}`), tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"applied":true`) {
		t.Fatalf("sync changed: status=%d body=%s", status, raw)
	}
	gitRows := matStore.byFactory(gitFacID)
	if len(gitRows) != 1 || !gitRows[0].Enabled || gitRows[0].WorkspaceID != "ws_m0" {
		t.Fatalf("expected 1 materialized automation on git sync apply, got %+v", gitRows)
	}
}

func TestPostgresAutomationSource_MaterializeStoreContract(t *testing.T) {
	var _ automation.MaterializeStore = (*pgsource.PostgresAutomationSource)(nil)

	src := pgsource.NewPostgresAutomationSource(nil)
	if err := src.UpsertAutomation(context.Background(), automation.FactoryAutomation{
		ID:          "aut_1",
		WorkspaceID: "ws_m0",
	}); err == nil {
		t.Fatal("expected error when pool is nil")
	}
	if _, err := src.DisableMissing(context.Background(), "fac_1", nil); err == nil {
		t.Fatal("expected error when pool is nil")
	}
}

func TestRegisterWorkerUtilityRoutesFallbackAndPersonaCRUD(t *testing.T) {
	idp := auth.NewMockProvider([]byte("m0-test-secret-key-32-bytes!!!!"), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_alice",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_m0"},
		Flags:      []string{"agent.admin.console"},
	})
	if err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterWorkerUtilityRoutes(api, t.TempDir())

	status, raw := m0Do(t, app, http.MethodPost, "/api/v1/workers/import/validate",
		[]byte(`{"source_path":"workers/impl/worker.md","fields":["name","workerRole","engine","model"]}`), tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("import validate: status=%d body=%s", status, raw)
	}

	status, raw = m0Do(t, app, http.MethodPut, "/api/v1/workers/foreman/persona",
		[]byte(`{"soul":"Foreman soul","memory":"Foreman memory"}`), tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("put persona: status=%d body=%s", status, raw)
	}

	status, raw = m0Do(t, app, http.MethodGet, "/api/v1/workers/foreman/persona", nil, tok)
	if status != http.StatusOK || !strings.Contains(string(raw), `"soul":"Foreman soul"`) {
		t.Fatalf("get persona: status=%d body=%s", status, raw)
	}
}
