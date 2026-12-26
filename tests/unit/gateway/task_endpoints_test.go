package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

// The task endpoints exist because a task - not a run - is the unit the budget,
// the delegation depth and the cancel-tree operate on (arch 10.5). Before them
// both routes returned 501 and the only way to see a task was to read the
// database directly.

type taskFixture struct {
	app *fiber.App
	idp *auth.MockProvider
	// Deliberately the INTERFACE, not *cluster.RunStateStore. A typed nil
	// pointer stored in an interface is not == nil, so the router's guard would
	// pass and the call would panic on a nil receiver. The "no store" case has
	// to be a true nil interface.
	runs   cluster.RunStore
	budget budget.TaskBudget
}

func newTaskFixture(t *testing.T, withRunStore bool) *taskFixture {
	t.Helper()
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * 60 * 60 * 1e9)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tb := budget.NewInMemoryTaskBudget()
	var runs cluster.RunStore
	if withRunStore {
		runs = cluster.NewRunStateStore()
	}
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, &enqueueRecorder{}, idem, idp, audit.NoopLedger{}, nil, nil, nil, tb, runs)
	return &taskFixture{app: app, idp: idp, runs: runs, budget: tb}
}

func (f *taskFixture) do(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+testToken(t, f.idp))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestTaskEndpointUnknownTaskIs404(t *testing.T) {
	f := newTaskFixture(t, true)
	code, _ := f.do(t, http.MethodGet, "/api/v1/tasks/tsk_nobody", nil)
	if code != http.StatusNotFound {
		t.Fatalf("an unknown task must be 404, not an empty 200 - otherwise a typo looks like an idle task; got %d", code)
	}
}

func TestTaskEndpointWithoutRunStoreIs503(t *testing.T) {
	f := newTaskFixture(t, false)
	code, _ := f.do(t, http.MethodGet, "/api/v1/tasks/tsk_x", nil)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("no run store must be 503 (misconfiguration), got %d", code)
	}
}

func TestTaskEndpointReportsRunsAndBudget(t *testing.T) {
	f := newTaskFixture(t, true)
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_a", TaskID: "tsk_t1", WorkspaceID: "ws_x", Status: cluster.RunQueued})
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_b", TaskID: "tsk_t1", WorkspaceID: "ws_x", Status: cluster.RunRunning})
	f.budget.SetLimit("tsk_t1", 5000)
	if err := f.budget.TryCharge(t.Context(), "tsk_t1", 1200); err != nil {
		t.Fatalf("TryCharge: %v", err)
	}

	code, body := f.do(t, http.MethodGet, "/api/v1/tasks/tsk_t1", nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if body["run_count"].(float64) != 2 {
		t.Fatalf("run_count = %v, want 2", body["run_count"])
	}
	runs := body["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("runs = %d entries, want 2", len(runs))
	}
	b := body["budget"].(map[string]any)
	if b["limit_tenths"].(float64) != 5000 || b["spent_tenths"].(float64) != 1200 || b["remaining_tenths"].(float64) != 3800 {
		t.Fatalf("budget block is wrong: %+v", b)
	}
}

func TestTaskEndpointHidesAnotherWorkspace(t *testing.T) {
	// A caller who cannot see the workspace must not learn the task exists, so
	// this is a 404 and not a 403: a 403 would confirm the id is real.
	f := newTaskFixture(t, true)
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_secret", TaskID: "tsk_secret", WorkspaceID: "ws_someone_else", Status: cluster.RunRunning})

	code, _ := f.do(t, http.MethodGet, "/api/v1/tasks/tsk_secret", nil)
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a task in another workspace", code)
	}
	code, _ = f.do(t, http.MethodPost, "/api/v1/tasks/tsk_secret/cancel", nil)
	if code != http.StatusNotFound {
		t.Fatalf("cancel status = %d, want 404 for a task in another workspace", code)
	}
}

func TestTaskCancelStopsLiveRunsOnly(t *testing.T) {
	f := newTaskFixture(t, true)
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_q", TaskID: "tsk_c", WorkspaceID: "ws_x", Status: cluster.RunQueued})
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_r", TaskID: "tsk_c", WorkspaceID: "ws_x", Status: cluster.RunRunning})
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_done", TaskID: "tsk_c", WorkspaceID: "ws_x", Status: cluster.RunCompleted})

	code, body := f.do(t, http.MethodPost, "/api/v1/tasks/tsk_c/cancel", nil)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if body["runs_killed"].(float64) != 2 {
		t.Fatalf("runs_killed = %v, want 2 - a finished run is not killed by a later cancel", body["runs_killed"])
	}
	if body["runs_total"].(float64) != 3 {
		t.Fatalf("runs_total = %v, want 3", body["runs_total"])
	}
	if s, _ := f.runs.Get("run_done"); s != cluster.RunCompleted {
		t.Fatalf("a completed run was overwritten to %q", s)
	}
	for _, id := range []string{"run_q", "run_r"} {
		if s, _ := f.runs.Get(id); s != cluster.RunCancelled {
			t.Fatalf("%s status = %q, want %q", id, s, cluster.RunCancelled)
		}
	}
}

func TestTaskCancelUnknownIs404(t *testing.T) {
	f := newTaskFixture(t, true)
	code, _ := f.do(t, http.MethodPost, "/api/v1/tasks/tsk_ghost/cancel", nil)
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", code)
	}
}

func TestDispatchWithCallerTaskIDGroupsRuns(t *testing.T) {
	f := newTaskFixture(t, true)
	code, body := f.do(t, http.MethodPost, "/api/v1/runs", map[string]any{
		"workspace_id": "ws_dispatch",
		"principal_id": "usr_test",
		"prompt":       "first",
		"idempotency_key": t.Name()+newKey(),
		"task_id":      "tsk_shared",
		"budget_usd":   2.5,
	})
	if code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%v)", code, body)
	}
	runID, _ := body["run_id"].(string)
	if runID == "" {
		t.Fatalf("no run_id in %v", body)
	}
	recs, listErr := f.runs.ListByTask("tsk_shared")
	if listErr != nil {
		t.Fatalf("ListByTask: %v", listErr)
	}
	if len(recs) != 1 || recs[0].RunID != runID {
		t.Fatalf("the run was not registered under the caller's task: %+v", recs)
	}
	if recs[0].Status != cluster.RunQueued {
		t.Fatalf("status = %q, want QUEUED - the tree must be populated at dispatch, not on the first event", recs[0].Status)
	}
	if got := f.budget.Limit("tsk_shared"); got != 2500 {
		t.Fatalf("limit = %d, want 2500 tenths for 2.50 USD", got)
	}

	// A second run joins the SAME task instead of minting a new one.
	code, body2 := f.do(t, http.MethodPost, "/api/v1/runs", map[string]any{
		"workspace_id": "ws_dispatch",
		"principal_id": "usr_test",
		"prompt":       "second",
		"idempotency_key": t.Name()+newKey(),
		"task_id":      "tsk_shared",
	})
	if code != http.StatusAccepted {
		t.Fatalf("second dispatch status = %d", code)
	}
	after, listErr2 := f.runs.ListByTask("tsk_shared")
	if listErr2 != nil {
		t.Fatalf("ListByTask: %v", listErr2)
	}
	if len(after) != 2 {
		t.Fatalf("the second run did not join the task: %+v", after)
	}
	if body2["task_id"] != "tsk_shared" {
		t.Fatalf("task_id = %v, want tsk_shared", body2["task_id"])
	}
}

func TestSecondDispatchCannotRaiseTheCeiling(t *testing.T) {
	// The task id is the budget key. If a later dispatch could overwrite the
	// limit, an over-spending agent would simply dispatch again with a bigger
	// budget_usd and lift its own ceiling.
	f := newTaskFixture(t, true)
	post := func(usd float64) {
		t.Helper()
		code, body := f.do(t, http.MethodPost, "/api/v1/runs", map[string]any{
			"workspace_id": "ws_dispatch",
			"principal_id": "usr_test",
			"prompt":       "x",
			"idempotency_key": t.Name()+newKey(),
			"task_id":      "tsk_fixed",
			"budget_usd":   usd,
		})
		if code != http.StatusAccepted {
			t.Fatalf("dispatch status = %d (%v)", code, body)
		}
	}
	post(1.0)
	if got := f.budget.Limit("tsk_fixed"); got != 1000 {
		t.Fatalf("limit = %d, want 1000", got)
	}
	post(99.0)
	if got := f.budget.Limit("tsk_fixed"); got != 1000 {
		t.Fatalf("limit = %d, want it unchanged at 1000 - a later run must not raise the ceiling", got)
	}
	post(0.1)
	if got := f.budget.Limit("tsk_fixed"); got != 1000 {
		t.Fatalf("limit = %d, want it unchanged at 1000 - lowering is refused too, so the rule stays one-directional", got)
	}
}

func TestDispatchRejectsMalformedTaskID(t *testing.T) {
	f := newTaskFixture(t, true)
	for _, bad := range []string{"tsk", "task_1", "tsk_has space", "tsk_" + string(make([]byte, 200)), "   "} {
		code, _ := f.do(t, http.MethodPost, "/api/v1/runs", map[string]any{
			"workspace_id": "ws_dispatch",
			"principal_id": "usr_test",
			"prompt":       "x",
			"idempotency_key": t.Name()+newKey(),
			"task_id":      bad,
		})
		if code != http.StatusBadRequest {
			t.Fatalf("task_id %q: status = %d, want 400", bad, code)
		}
	}
}

var keySeq int

// newKey returns a fresh idempotency key suffix, so each dispatch is its own run.
func newKey() string {
	keySeq++
	return "-" + strconv.Itoa(keySeq)
}
