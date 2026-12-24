package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

type spySteerPub struct {
	ws      string
	runID   string
	payload []byte
}

func (s *spySteerPub) PublishSteer(_ context.Context, ws, runID string, payload []byte) error {
	s.ws = ws
	s.runID = runID
	s.payload = payload
	return nil
}

func TestRunSteerRoute(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-steer-secret-32-bytes-long!!"), "iss", "aud")
	tok, _ := idp.Issue(auth.Principal{ID: "usr_ops", Kind: auth.KindHuman, Workspaces: []string{"ws_demo"}, ExpiresAt: time.Now().Add(time.Hour)})
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_abc", WorkspaceID: "ws_demo", Status: cluster.RunRunning})
	pub := &spySteerPub{}

	app := fiber.New()
	RegisterRunSteerRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), runs, pub)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs/run_abc/steer", bytes.NewBufferString(`{"text":"focus on tests"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	if pub.ws != "ws_demo" || pub.runID != "run_abc" {
		t.Fatalf("unexpected publish target: ws=%q run=%q", pub.ws, pub.runID)
	}
	var sent map[string]any
	_ = json.Unmarshal(pub.payload, &sent)
	if sent["text"] != "focus on tests" || sent["principal_id"] != "usr_ops" {
		t.Fatalf("unexpected payload: %+v", sent)
	}
}
