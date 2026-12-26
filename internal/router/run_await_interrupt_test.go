package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

type spyInterruptNats struct {
	mu       sync.Mutex
	subjects []string
	payloads []string
}

func (s *spyInterruptNats) Publish(subject string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subjects = append(s.subjects, subject)
	s.payloads = append(s.payloads, string(data))
	return nil
}

func TestRunAwaitAndInterruptRoutes(t *testing.T) {
	oldNats := natsCancelClient
	spy := &spyInterruptNats{}
	natsCancelClient = spy
	defer func() { natsCancelClient = oldNats }()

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

	// 4. Interrupt live run publishes NATS interrupt and leaves run RUNNING.
	st, out = do(http.MethodPost, "/api/v1/runs/run_live_1/interrupt", nil)
	if st != http.StatusOK || out["interrupted"] != true {
		t.Fatalf("interrupt live: status=%d body=%+v", st, out)
	}
	if gotStatus, _ := runs.Get("run_live_1"); gotStatus != cluster.RunRunning {
		t.Fatalf("interrupt must not cancel run; status = %q", gotStatus)
	}
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.subjects) != 1 || spy.subjects[0] != "aegis.v1.ws_w1.run.interrupt" || spy.payloads[0] != "run_live_1" {
		t.Fatalf("unexpected NATS publish: subjects=%v payloads=%v", spy.subjects, spy.payloads)
	}
}
