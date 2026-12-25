package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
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
