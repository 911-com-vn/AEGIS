package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/stream"
)

func TestCancelRunRoute_LiveAndTerminalAndAuthz(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-cancel-run-secret-32-bytes!"), "iss", "aud")
	ledger := audit.NoopLedger{}
	api := NewAPIGroup(app, idp, ledger)
	hub := stream.NewHub()
	runStore := cluster.NewRunStateStore()

	now := time.Now().UTC()
	runStore.SetRecord(cluster.RunRecord{
		RunID:       "run_live_1",
		TaskID:      "tsk_1",
		WorkspaceID: "ws_default",
		Status:      cluster.RunRunning,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	runStore.SetRecord(cluster.RunRecord{
		RunID:       "run_done_1",
		TaskID:      "tsk_1",
		WorkspaceID: "ws_default",
		Status:      cluster.RunCompleted,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	runStore.SetRecord(cluster.RunRecord{
		RunID:       "run_other_ws",
		TaskID:      "tsk_2",
		WorkspaceID: "ws_other",
		Status:      cluster.RunRunning,
		CreatedAt:   now,
		UpdatedAt:   now,
	})

	RegisterRoutes(app, api, hub, nil, nil, idp, ledger, nil, nil, nil, nil, runStore)

	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_op",
		Kind:       auth.KindHuman,
		Email:      "op@local",
		Workspaces: []string{"ws_default"},
		Flags:      []string{"agent.admin.console"},
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	postCancel := func(runID string) (*http.Response, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+runID+"/cancel", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("POST cancel %s: %v", runID, err)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp, body
	}

	// 1. Live run -> cancelled=true, status=CANCELLED in store.
	r1, b1 := postCancel("run_live_1")
	if r1.StatusCode != http.StatusOK || b1["cancelled"] != true || b1["status"] != "CANCELLED" {
		t.Fatalf("live cancel failed: status=%d body=%v", r1.StatusCode, b1)
	}
	if rec, ok := runStore.Record("run_live_1"); !ok || rec.Status != cluster.RunCancelled {
		t.Fatalf("expected run_live_1 CANCELLED in store, got ok=%v rec=%+v", ok, rec)
	}

	// 2. Already completed -> idempotent cancelled=false, already_terminal=true, status preserved.
	r2, b2 := postCancel("run_done_1")
	if r2.StatusCode != http.StatusOK || b2["cancelled"] != false || b2["already_terminal"] != true {
		t.Fatalf("terminal cancel failed: status=%d body=%v", r2.StatusCode, b2)
	}
	if rec, ok := runStore.Record("run_done_1"); !ok || rec.Status != cluster.RunCompleted {
		t.Fatalf("terminal run must stay COMPLETED, got %+v", rec)
	}

	// 3. Admins control runs in every workspace; TestForeignRunLooksUnknown
	// covers the 404 for callers without the admin flag.
	r3, b3 := postCancel("run_other_ws")
	if r3.StatusCode != http.StatusOK || b3["cancelled"] != true {
		t.Fatalf("admin cross-workspace cancel: status=%d body=%v", r3.StatusCode, b3)
	}

	// 4. Unknown run -> 404.
	r4, _ := postCancel("run_does_not_exist")
	if r4.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown run, got %d", r4.StatusCode)
	}
}

type cancelRecorder struct {
	subjects, payloads []string
	err                error
}

func (r *cancelRecorder) Publish(subject string, payload []byte) error {
	if r.err != nil {
		return r.err
	}
	r.subjects = append(r.subjects, subject)
	r.payloads = append(r.payloads, string(payload))
	return nil
}

func withCancelClient(t *testing.T, c NatsCancelClient) {
	t.Helper()
	prev := natsCancelClient
	natsCancelClient = c
	t.Cleanup(func() { natsCancelClient = prev })
}

// The API must not claim an agent was stopped when the order never left.
func TestCancelReportsUndeliveredOrder(t *testing.T) {
	withCancelClient(t, &cancelRecorder{err: errors.New("nats: connection closed")})
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-cancel-run-secret-32-bytes!"), "iss", "aud")
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_u", TaskID: "tsk_u", WorkspaceID: "ws_default", Status: cluster.RunRunning})
	RegisterRoutes(app, NewAPIGroup(app, idp, audit.NoopLedger{}), stream.NewHub(), nil, nil, idp, audit.NoopLedger{}, nil, nil, nil, nil, runs)
	tok, err := idp.Issue(auth.Principal{ID: "usr_op", Kind: auth.KindHuman, Workspaces: []string{"ws_default"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/runs/run_u/cancel", "/api/v1/tasks/tsk_u/cancel"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s: status %d, want 503", path, resp.StatusCode)
		}
		if st, _ := runs.Get("run_u"); st != cluster.RunRunning {
			t.Errorf("%s: run marked %s although the cancel was not delivered", path, st)
		}
	}
}

func TestWorkItemCancelStopsItsRun(t *testing.T) {
	rec := &cancelRecorder{}
	withCancelClient(t, rec)
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	runs := cluster.NewRunStateStore()
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-cancel-run-secret-32-bytes!"), "iss", "aud")
	RegisterWorkItemRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), svc, runs)
	wi, _, err := svc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.", BudgetUSD: 5, CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_ = svc.Advance(context.Background(), wi.ID)
	}
	tok := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})
	status, raw := wifRequest(t, app, http.MethodPost, "/api/v1/work-items/"+wi.ID+"/cancel", tok, map[string]any{"reason": "stop"})
	var body struct {
		Runs []string `json:"runs_cancelled"`
	}
	_ = json.Unmarshal(raw, &body)
	if status != http.StatusOK || len(body.Runs) != 1 {
		t.Fatalf("cancel: status=%d body=%s", status, raw)
	}
	if len(rec.payloads) != 1 || rec.payloads[0] != body.Runs[0] || rec.subjects[0] != "aegis.v1."+wifWorkspace+".run.cancel" {
		t.Fatalf("published %v %v, want one cancel for %s", rec.subjects, rec.payloads, body.Runs[0])
	}
	if st, _ := runs.Get(body.Runs[0]); st != cluster.RunCancelled {
		t.Fatalf("run status = %q, want CANCELLED", st)
	}
}

func TestCancelOfAQueuedRunIsRecorded(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_waits", Status: cluster.RunQueued})
	runs.SetRecord(cluster.RunRecord{RunID: "run_sent", Status: cluster.RunQueued, NodeID: "node_a"})
	withCancelClient(t, &cancelRecorder{})
	old := cancelCascade
	WireRunCancelCascade(runs, nil)
	t.Cleanup(func() { cancelCascade = old })
	for id, want := range map[string]string{"run_waits": cluster.RunCancelled, "run_sent": cluster.RunQueued} {
		if err := EmitRunCancel(t.Context(), "ws", id); err != nil {
			t.Fatal(err)
		}
		if got, _ := runs.Get(id); got != want {
			t.Errorf("%s is %s, want %s", id, got, want)
		}
	}
}
