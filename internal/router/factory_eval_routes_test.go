package router

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/gofiber/fiber/v3"
)

const f18RouteSnap = "fdef_01ARZ3NDEKTSV4RRFFQ69G5FAV"

type f18RouteFactoryStore struct {
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
}

func (s *f18RouteFactoryStore) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	f, ok := s.factories[id]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	return f, nil
}

func (s *f18RouteFactoryStore) Snapshot(_ context.Context, id string) (definition.Snapshot, error) {
	snap, ok := s.snapshots[id]
	if !ok {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return snap, nil
}

func f18RouteFixture(t *testing.T) (*fiber.App, *auth.MockProvider, *eval.MemoryStore, string, string) {
	t.Helper()
	fsys := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: Route Fixture
repositories:
  - owner: acme
    name: widget
scorerDefaults:
  model: claude-haiku-4-5
workerDefaults:
  model: claude-haiku-4-5
x-aegis:
  judgeDefaults:
    provider: anthropic
    model: claude-haiku-4-5
    route: judge-default
  evaluation:
    benchmarkBudgetUsd: 10
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: impl
      prompt:
        file: stages/implement.md
      to: end
`)},
		"stages/implement.md": &fstest.MapFile{Data: []byte("Implement with tests.\n")},
		"workers/foreman/worker.md": &fstest.MapFile{Data: []byte("---\nworkerRole: foreman\n---\nCoordinate.\n")},
		"workers/impl/worker.md": &fstest.MapFile{Data: []byte("---\ndescription: Impl\n---\nImplement.\n")},
		"scorers/quality/scorer.md": &fstest.MapFile{Data: []byte(`---
name: Code Quality
stages:
  - implement
labels:
  - value: clean
    score: 1.0
  - value: block
    score: 0.0
passingScore: 0.8
samplingRate: 100
x-aegis:
  judge:
    provider: anthropic
    model: claude-haiku-4-5
    route: judge-default
---
Check diff quality.
`)},
		"benchmarks/regression/suite.yaml": &fstest.MapFile{Data: []byte(`name: Regression Bench
worker: impl
configurations:
  - name: control
    workers:
      - worker: impl
        model: claude-haiku-4-5
tasks:
  - fix-bug
`)},
		"benchmarks/regression/tasks/fix-bug.yaml": &fstest.MapFile{Data: []byte(`title: Fix bug
prompt: Fix the failing case.
successCriteria: Tests pass and no regressions.
startingRepoRefs:
  - github.com:acme/widget@0123456789abcdef0123456789abcdef01234567
`)},
	}
	tree, diags := definition.Load(fsys)
	if tree == nil || hasErrorDiagnostics(diags) {
		t.Fatalf("fixture invalid: %v", diags)
	}
	snap := definition.Snapshot{ID: f18RouteSnap, FactoryID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", WorkspaceID: "ws_f18", Files: tree.Files}
	fstores := &f18RouteFactoryStore{
		factories: map[string]definition.Factory{
			"fac_01ARZ3NDEKTSV4RRFFQ69G5FAV": {ID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", WorkspaceID: "ws_f18", DefinitionID: f18RouteSnap},
			"fac_other":                       {ID: "fac_other", WorkspaceID: "ws_other", DefinitionID: f18RouteSnap},
		},
		snapshots: map[string]definition.Snapshot{f18RouteSnap: snap},
	}
	store := eval.NewMemoryStore()
	env := []string{
		`AEGIS_EVAL_JUDGE_ROUTES={"judge-default":{"provider":"anthropic","base_url":"https://judge.invalid/v1","api_key_env":"AEGIS_F18_KEY","model":"claude-haiku-4-5","timeout_ms":1000}}`,
		"AEGIS_EVAL_JUDGE_DEFAULT_ROUTE=judge-default",
	}
	svc := eval.NewService(eval.Config{
		Store: store, Definitions: fstores, Budget: budget.NewInMemoryTaskBudget(),
		Env: env, Judge: &f18RouteJudge{},
	})
	idp := auth.NewMockProvider([]byte("f18-route-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	RegisterEvalRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, EvalDeps{
		Store: store, Service: svc, Factory: fstores, Env: env,
		RunContext: func(_ context.Context, runID string) (eval.RunContext, error) {
			if runID == "run_1" {
				return eval.RunContext{
					RunID: "run_1", WorkspaceID: "ws_f18",
					FactoryID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", State: "running",
				}, nil
			}
			return eval.RunContext{}, eval.ErrNotFound
		},
	})
	human, err := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_f18"}})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := idp.Issue(auth.Principal{ID: "agt_bob", Kind: auth.KindAgent, Workspaces: []string{"ws_f18"}})
	if err != nil {
		t.Fatal(err)
	}
	return app, idp, store, human, agent
}

type f18RouteJudge struct{}

func (j *f18RouteJudge) Call(_ context.Context, _ eval.JudgeSpec, _ eval.JudgePrompt) (eval.JudgeOutput, error) {
	return eval.JudgeOutput{RawContent: `{"classification":"clean","reasoning":"ok"}`, InputTokens: 100, OutputTokens: 20}, nil
}

func f18RouteReq(t *testing.T, app *fiber.App, method, path, token string, body any, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestF18RoutesCanonicalFiveAndOptional(t *testing.T) {
	app, idp, store, human, agent := f18RouteFixture(t)
	_ = idp
	// Unauthenticated → 401 on every route.
	for _, p := range []string{
		"/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/scorers",
		"/api/v1/scorers/quality/results?factory_id=fac_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		"/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks",
		"/api/v1/benchmarks/runs/brun_01ARZ3NDEKTSV4RRFFQ69G5FAV",
	} {
		if status, _ := f18RouteReq(t, app, http.MethodGet, p, "", nil, nil); status != http.StatusUnauthorized {
			t.Fatalf("expected 401 for %s, got %d", p, status)
		}
	}
	// 6.1 GET scorers with stats.
	status, body := f18RouteReq(t, app, http.MethodGet, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/scorers?include_stats=true", human, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("6.1 status=%d body=%v", status, body)
	}
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("6.1 expected 1 scorer, got %v", items)
	}
	sc := items[0].(map[string]any)
	if sc["rubric_sha256"] == "" || sc["stats_24h"] == nil {
		t.Fatalf("6.1 missing rubric_sha256/stats_24h: %v", sc)
	}
	if judge := sc["judge"].(map[string]any); judge["resolved"] != true {
		t.Fatalf("6.1 judge unresolved: %v", judge)
	}
	// 6.2 results (empty initially).
	status, body = f18RouteReq(t, app, http.MethodGet, "/api/v1/scorers/quality/results?factory_id=fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", human, nil, nil)
	if status != http.StatusOK || len(body["items"].([]any)) != 0 {
		t.Fatalf("6.2 status=%d body=%v", status, body)
	}
	status, _ = f18RouteReq(t, app, http.MethodGet, "/api/v1/scorers/quality/results", human, nil, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("6.2 missing factory_id expected 400, got %d", status)
	}
	// 6.3 benchmarks list.
	status, body = f18RouteReq(t, app, http.MethodGet, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks", human, nil, nil)
	if status != http.StatusOK || len(body["items"].([]any)) != 1 {
		t.Fatalf("6.3 status=%d body=%v", status, body)
	}
	// The console shows this as a badge.
	if pc, _ := body["items"].([]any)[0].(map[string]any)["practice_clone"].(map[string]any); pc["enabled"] == nil {
		t.Fatalf("6.3 practice_clone missing: %v", body)
	}
	// 6.4 launch with Idempotency-Key + replay.
	launch := map[string]any{"repetitions": 1, "budget_usd": 5.0}
	status, body = f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/runs", human, launch, map[string]string{"Idempotency-Key": "f18-idem-1"})
	if status != http.StatusAccepted || body["trials_total"] != float64(1) {
		t.Fatalf("6.4 status=%d body=%v", status, body)
	}
	runID := body["id"].(string)
	if !strings.HasPrefix(runID, "brun_") {
		t.Fatalf("6.4 bad run id: %s", runID)
	}
	status, body = f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/runs", human, launch, map[string]string{"Idempotency-Key": "f18-idem-1"})
	if status != http.StatusOK || body["idempotent_replay"] != true || body["id"] != runID {
		t.Fatalf("6.4 replay status=%d body=%v", status, body)
	}
	// 6.4 invalid repetitions / unknown configuration.
	if st, _ := f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/runs", human, map[string]any{"repetitions": 99}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("6.4 invalid repetitions expected 422, got %d", st)
	}
	if st, _ := f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/runs", human, map[string]any{"configurations": []string{"bogus"}}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("6.4 unknown configuration expected 422, got %d", st)
	}
	// 6.5 get run.
	status, body = f18RouteReq(t, app, http.MethodGet, "/api/v1/benchmarks/runs/"+runID, human, nil, nil)
	if status != http.StatusOK || body["id"] != runID {
		t.Fatalf("6.5 status=%d body=%v", status, body)
	}
	// Optional cancel.
	status, body = f18RouteReq(t, app, http.MethodPost, "/api/v1/benchmarks/runs/"+runID+"/cancel", human, nil, nil)
	if status != http.StatusOK || body["status"] != "cancelled" {
		t.Fatalf("cancel status=%d body=%v", status, body)
	}
	// Optional manual result on non-terminal run → 409 run_not_terminal.
	status, body = f18RouteReq(t, app, http.MethodPost, "/api/v1/scorers/quality/results", human,
		map[string]any{"factory_id": "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", "run_id": "run_1", "state": "running"}, nil)
	if status != http.StatusConflict || body["error"] != eval.ErrCodeRunNotTerminal {
		t.Fatalf("manual non-terminal status=%d body=%v", status, body)
	}
	// Optional promote (human only) → 201, redacted + pinned SHA.
	status, body = f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/tasks/promote", human,
		map[string]any{
			"task_slug": "promoted-bug", "trace": "failed with sk-abcdefghijklmnopqrstuvwxyz1234",
			"starting_repo_refs": []string{"github.com:acme/widget@0123456789abcdef0123456789abcdef01234567"},
		}, nil)
	if status != http.StatusCreated || strings.Contains(body["yaml"].(string), "sk-abcdefghijklmnopqrstuvwxyz1234") {
		t.Fatalf("promote status=%d body=%v", status, body)
	}
	if st, _ := f18RouteReq(t, app, http.MethodPost, "/api/v1/factories/fac_01ARZ3NDEKTSV4RRFFQ69G5FAV/benchmarks/regression/tasks/promote", agent,
		map[string]any{"task_slug": "promoted-bug"}, nil); st != http.StatusForbidden {
		t.Fatalf("promote agent expected 403, got %d", st)
	}
	// Cross-workspace isolation → 404.
	f18RouteInsertForeignRun(t, store)
	status, _ = f18RouteReq(t, app, http.MethodGet, "/api/v1/benchmarks/runs/brun_01ARZ3NDEKTSV4RRFFQ69G5H000", human, nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace run expected 404, got %d", status)
	}
	// DTO allowlist: no secret or budget_task_id exposed in result rows.
	_ = f18RouteInsertResult(t, store)
	status, body = f18RouteReq(t, app, http.MethodGet, "/api/v1/scorers/quality/results?factory_id=fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", human, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("results status=%d", status)
	}
	raw := mustMarshal(body)
	for _, forbidden := range []string{"budget_task_id", "dedupe_key", "api_key_env", "supersedes_id"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("DTO leaked %s: %s", forbidden, raw)
		}
	}
	_ = time.Now
}

func f18RouteInsertForeignRun(t *testing.T, store *eval.MemoryStore) {
	t.Helper()
	_, _, _, err := store.CreateBenchmarkRun(context.Background(), eval.BenchmarkRun{
		ID: "brun_01ARZ3NDEKTSV4RRFFQ69G5H000", WorkspaceID: "ws_other",
		FactoryID: "fac_other", Status: eval.RunQueued, TrialsTotal: 1,
		CreatedAt: time.Now().UTC(), CreatedBy: "usr_other",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func f18RouteInsertResult(t *testing.T, store *eval.MemoryStore) error {
	t.Helper()
	yes := true
	score := 1.0
	_, _, err := store.InsertScorerResult(context.Background(), eval.ScorerResult{
		ID: "scor_01ARZ3NDEKTSV4RRFFQ69G5FAV", WorkspaceID: "ws_f18",
		FactoryID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV", DefinitionSnapshotID: f18RouteSnap,
		ScorerSlug: "quality", ScorerName: "Code Quality",
		ScorerSHA256: strings.Repeat("a", 64), TargetKind: eval.TargetStage,
		SubjectKind: eval.SubjectRun, SubjectID: "run_1", RunID: "run_1",
		Status: eval.ScorerSucceeded, Classification: "clean", Score: &score, Passed: &yes,
		BudgetTaskID: "scor:wi_1", DedupeKey: "test|1", IsCurrent: true,
		CreatedAt: time.Now().UTC(),
	})
	return err
}

func mustMarshal(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}


