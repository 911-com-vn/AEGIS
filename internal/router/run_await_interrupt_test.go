package router

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

func TestRunAwaitAndInterruptRoutes(t *testing.T) {
	oldRequest := requestRunInterrupt
	defer func() { requestRunInterrupt = oldRequest }()
	var asked []string
	var answer bool
	var answerErr error
	requestRunInterrupt = func(_ context.Context, ws, run string) (bool, error) {
		asked = append(asked, ws+"/"+run)
		return answer, answerErr
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("wave1-secret-32-bytes-long-test!"), "iss", "aud")
	hub := stream.NewHub()
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_done_1",
		TaskID:      "tsk_1",
		WorkspaceID: "ws_w1",
		Status:      cluster.RunCompleted,
		Engine:      "deepseek",
		CostUSD:     0.01,
		DurationMS:  900,
	})
	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_live_1",
		TaskID:      "tsk_2",
		WorkspaceID: "ws_w1",
		Status:      cluster.RunRunning,
	})
	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_queued_1",
		WorkspaceID: "ws_w1",
		Status:      cluster.RunQueued,
	})
	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_other_ws",
		TaskID:      "tsk_3",
		WorkspaceID: "ws_secret",
		Status:      cluster.RunRunning,
	})

	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	RegisterRoutes(app, api, hub, nil, nil, idp, nil, nil, nil, nil, nil, runs)

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_w1"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Await terminal run returns 200 immediately with ops fields.
	st, out := do(http.MethodPost, "/api/v1/runs/run_done_1/await", map[string]any{"timeout_ms": 500})
	if st != http.StatusOK || out["run_id"] != "run_done_1" || out["engine"] != "deepseek" {
		t.Fatalf("await done: status=%d body=%+v", st, out)
	}

	// 2. Await live run with short timeout returns 202 still_running.
	st, out = do(http.MethodPost, "/api/v1/runs/run_live_1/await?timeout_ms=25", nil)
	if st != http.StatusAccepted || out["status"] != "still_running" {
		t.Fatalf("await live: status=%d body=%+v", st, out)
	}

	// 3. Cross-workspace await and interrupt return 404.
	if st, _ = do(http.MethodPost, "/api/v1/runs/run_other_ws/await?timeout_ms=10", nil); st != http.StatusNotFound {
		t.Fatalf("await other ws: status=%d, want 404", st)
	}
	if st, _ = do(http.MethodPost, "/api/v1/runs/run_other_ws/interrupt", nil); st != http.StatusNotFound {
		t.Fatalf("interrupt other ws: status=%d, want 404", st)
	}

	// A huge timeout is capped, not overflowed into a negative one.
	if got := awaitTimeout(math.MaxInt64); got != mcpAwaitMax {
		t.Fatalf("awaitTimeout(max) = %v", got)
	}

	// 4. An interrupt succeeds only if the node confirms it, and does not cancel.
	for _, tc := range []struct {
		run    string
		answer bool
		err    error
		status int
		body   string
	}{
		{"run_live_1", true, nil, http.StatusOK, ""},
		{"run_live_1", false, nil, http.StatusConflict, "run_not_interruptible"},
		{"run_live_1", false, errInterruptNoAnswer, http.StatusGatewayTimeout, "interrupt_not_confirmed"},
		{"run_live_1", false, errInterruptUnwired, http.StatusServiceUnavailable, "interrupt_not_delivered"},
		{"run_queued_1", true, nil, http.StatusConflict, "run_not_started"},
	} {
		answer, answerErr = tc.answer, tc.err
		st, out = do(http.MethodPost, "/api/v1/runs/"+tc.run+"/interrupt", nil)
		if st != tc.status || (tc.body != "" && out["error"] != tc.body) || (out["interrupted"] == true) != (st == http.StatusOK) {
			t.Fatalf("interrupt %+v: status=%d body=%+v", tc, st, out)
		}
	}
	if st, out = do(http.MethodPost, "/api/v1/runs/run_done_1/interrupt", nil); out["already_terminal"] != true {
		t.Fatalf("interrupt finished run: status=%d body=%+v", st, out)
	}
	if len(asked) != 4 || asked[0] != "ws_w1/run_live_1" {
		t.Fatalf("nodes asked about %v", asked)
	}
	if got, _ := runs.Get("run_live_1"); got != cluster.RunRunning {
		t.Fatalf("interrupt must not cancel run; status = %q", got)
	}
}
