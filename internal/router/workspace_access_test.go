package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

type wsAccessFixture struct {
	app   *fiber.App
	runs  *cluster.RunStateStore
	enq   *staff2SpyEnqueuer
	pub   *spySteerPub
	low   string // member of ws_a only
	admin string // admin flag, member of no workspace
}

// newWSAccessFixture holds run_a in ws_a and run_b (prompt "secret-b") in ws_b.
func newWSAccessFixture(t *testing.T) *wsAccessFixture {
	t.Helper()
	f := &wsAccessFixture{runs: cluster.NewRunStateStore(), enq: &staff2SpyEnqueuer{}, pub: &spySteerPub{}}
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_a", TaskID: "tsk_a", WorkspaceID: "ws_a", Status: cluster.RunFailed, PromptPreview: "own-a"})
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_b", TaskID: "tsk_b", WorkspaceID: "ws_b", Status: cluster.RunFailed, PromptPreview: "secret-b"})
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_b_live", TaskID: "tsk_b", WorkspaceID: "ws_b", Status: cluster.RunRunning, PromptPreview: "secret-b"})

	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	fq, err := queue.NewFollowupQueue("")
	if err != nil {
		t.Fatal(err)
	}
	f.app = fiber.New()
	api := NewAPIGroup(f.app, idp, audit.NoopLedger{})
	idem := idempotency.NewInMemoryStore(time.Hour)
	RegisterRoutes(f.app, api, stream.NewHub(), f.enq, idem, idp, audit.NoopLedger{}, nil, nil, nil, budget.NewInMemoryTaskBudget(), f.runs)
	RegisterRunSteerRoutes(api, f.runs, f.pub)
	RegisterSystemWiringRoutes(api, SystemWiringDeps{Followups: fq, Runs: f.runs})
	RegisterAttentionRoutes(api, fakeApprovalLister{items: []capability.Approval{
		{ID: "apr_a", Action: "own-a", WorkspaceID: "ws_a"},
		{ID: "apr_b", Action: "secret-b", WorkspaceID: "ws_b"},
	}}, f.runs, fakeAlertLister{
		{ID: "1", WorkspaceID: "ws_a", Title: "own-a", Worker: "impl", Count: 1},
		{ID: "2", WorkspaceID: "ws_b", Title: "secret-b", Worker: "impl", Count: 1},
	})

	issue := func(p auth.Principal) string {
		p.Kind, p.ExpiresAt = auth.KindHuman, time.Now().Add(time.Hour)
		tok, err := idp.Issue(p)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	f.low = issue(auth.Principal{ID: "usr_low", Workspaces: []string{"ws_a"}})
	f.admin = issue(auth.Principal{ID: "usr_admin", Flags: []string{"agent.admin.console"}})
	return f
}

func (f *wsAccessFixture) call(t *testing.T, method, path, tok, body string) (int, string) {
	t.Helper()
	resp := doJSON(t, f.app, method, path, tok, body)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

func TestRunListsAreLimitedToAccessibleWorkspaces(t *testing.T) {
	f := newWSAccessFixture(t)
	addBackgroundWait(t, "run_b_live", "secret-b")
	for _, path := range []string{"/api/v1/runs", "/api/v1/runs?limit=10", "/api/v1/runs/search?q=run", "/api/v1/attention"} {
		if code, body := f.call(t, http.MethodGet, path, f.low, ""); code != http.StatusOK || strings.Contains(body, "secret-b") || !strings.Contains(body, "own-a") {
			t.Errorf("member %s: %d %s", path, code, body)
		}
		if code, body := f.call(t, http.MethodGet, path, f.admin, ""); code != http.StatusOK || !strings.Contains(body, "secret-b") || !strings.Contains(body, "own-a") {
			t.Errorf("admin %s: %d %s", path, code, body)
		}
	}
	if _, body := f.call(t, http.MethodGet, "/api/v1/runs?limit=10", f.low, ""); !strings.Contains(body, `"total":1`) {
		t.Errorf("total counts hidden runs: %s", body)
	}
}

// Every per-run route must answer for a foreign run exactly as for an unknown
// one, and must not act on it.
func TestForeignRunLooksUnknown(t *testing.T) {
	f := newWSAccessFixture(t)
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/runs/ID", ""},
		{http.MethodGet, "/api/v1/runs/ID/events", ""},
		{http.MethodPost, "/api/v1/runs/ID/cancel", ""},
		{http.MethodPost, "/api/v1/runs/ID/steer", `{"text":"hijack"}`},
		{http.MethodGet, "/api/v1/runs/ID/followups", ""},
		{http.MethodPost, "/api/v1/runs/ID/followups", `{"text":"hijack"}`},
		{http.MethodPost, "/api/v1/runs/ID/followups/pause", `{"paused":true}`},
		{http.MethodDelete, "/api/v1/runs/ID/followups/fu_1", ""},
	} {
		c1, foreign := f.call(t, r.method, strings.Replace(r.path, "ID", "run_b_live", 1), f.low, r.body)
		c2, unknown := f.call(t, r.method, strings.Replace(r.path, "ID", "run_nobody", 1), f.low, r.body)
		if c1 != c2 || strings.ReplaceAll(foreign, "run_b_live", "run_nobody") != unknown {
			t.Errorf("%s %s: foreign %d %s, unknown %d %s", r.method, r.path, c1, foreign, c2, unknown)
		}
		if r.path != "/api/v1/runs/ID" && c1 != http.StatusNotFound {
			t.Errorf("%s %s: got %d want 404", r.method, r.path, c1)
		}
	}
	if f.pub.runID != "" {
		t.Errorf("steer reached %s", f.pub.runID)
	}
	if rec, _ := f.runs.Record("run_b_live"); rec.Status != cluster.RunRunning {
		t.Errorf("foreign run changed to %s", rec.Status)
	}
}

func TestAdminControlsRunsInEveryWorkspace(t *testing.T) {
	f := newWSAccessFixture(t)
	for _, r := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/v1/tasks/tsk_b", "", http.StatusOK},
		{http.MethodPost, "/api/v1/runs/run_b_live/steer", `{"text":"x"}`, http.StatusAccepted},
		{http.MethodPost, "/api/v1/runs/run_b_live/followups", `{"text":"x"}`, http.StatusCreated},
		{http.MethodPost, "/api/v1/runs/run_b_live/cancel", "", http.StatusOK},
		{http.MethodPost, "/api/v1/runs", `{"workspace_id":"ws_b","prompt":"x","idempotency_key":"k"}`, http.StatusAccepted},
	} {
		if code, body := f.call(t, r.method, r.path, f.admin, r.body); code != r.want {
			t.Errorf("%s %s: got %d want %d (%s)", r.method, r.path, code, r.want, body)
		}
	}
}

func TestDispatchRequiresWorkspaceAccess(t *testing.T) {
	f := newWSAccessFixture(t)
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"own workspace", `{"idempotency_key":"KEY","workspace_id":"ws_a","prompt":"x"}`, http.StatusAccepted},
		{"own task", `{"idempotency_key":"KEY","workspace_id":"ws_a","prompt":"x","task_id":"tsk_a"}`, http.StatusAccepted},
		{"foreign workspace", `{"idempotency_key":"KEY","workspace_id":"ws_b","prompt":"x"}`, http.StatusForbidden},
		{"no workspace means ws_default", `{"idempotency_key":"KEY","prompt":"x"}`, http.StatusForbidden},
		{"foreign task from own workspace", `{"idempotency_key":"KEY","workspace_id":"ws_a","prompt":"x","task_id":"tsk_b"}`, http.StatusNotFound},
	} {
		before := len(f.enq.tasks)
		code, body := f.call(t, http.MethodPost, "/api/v1/runs", f.low, strings.Replace(tc.body, "KEY", tc.name, 1))
		if code != tc.want {
			t.Errorf("%s: got %d want %d (%s)", tc.name, code, tc.want, body)
		}
		if enqueued := len(f.enq.tasks) > before; enqueued != (tc.want == http.StatusAccepted) {
			t.Errorf("%s: enqueued=%v", tc.name, enqueued)
		}
	}
}

// A task is hidden when ANY of its runs is, whichever record comes first.
func TestMixedWorkspaceTaskIsHidden(t *testing.T) {
	f := newWSAccessFixture(t)
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_a2", TaskID: "tsk_b", WorkspaceID: "ws_a", Status: cluster.RunRunning})
	if code, _ := f.call(t, http.MethodGet, "/api/v1/tasks/tsk_b", f.low, ""); code != http.StatusNotFound {
		t.Errorf("GET: got %d want 404", code)
	}
	if code, _ := f.call(t, http.MethodPost, "/api/v1/tasks/tsk_b/cancel", f.low, ""); code != http.StatusNotFound {
		t.Errorf("cancel: got %d want 404", code)
	}
}

func TestApprovalListIsLimitedToAccessibleWorkspaces(t *testing.T) {
	store := newStaff2MemApprovalStore()
	for _, a := range []capability.Approval{
		{ID: "apr_a", Action: "own-a", WorkspaceID: "ws_a"},
		{ID: "apr_b", Action: "secret-b", WorkspaceID: "ws_b"},
	} {
		if err := store.Create(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	f := newWSAccessFixture(t)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	f.app = fiber.New()
	RegisterApprovalRoutesWithDeps(NewAPIGroup(f.app, idp, audit.NoopLedger{}), store, nil, nil, nil, audit.NoopLedger{})
	if _, body := f.call(t, http.MethodGet, "/api/v1/approvals", f.low, ""); strings.Contains(body, "secret-b") || !strings.Contains(body, "own-a") {
		t.Errorf("member: %s", body)
	}
	if _, body := f.call(t, http.MethodGet, "/api/v1/approvals", f.admin, ""); !strings.Contains(body, "secret-b") {
		t.Errorf("admin: %s", body)
	}
}

func addBackgroundWait(t *testing.T, runID, command string) {
	t.Helper()
	RecordBackgroundWait(worker.BackgroundWait{RunID: runID, Command: command, Reason: "waiting"})
	t.Cleanup(func() { RecordBackgroundWait(worker.BackgroundWait{RunID: runID}) })
}
