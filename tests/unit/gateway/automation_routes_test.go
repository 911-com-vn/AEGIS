package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

type fakeDispatchEnqueuer struct{ tasks []queue.DispatchTask }

func (f *fakeDispatchEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	f.tasks = append(f.tasks, t)
	return "task_" + t.RunID, nil
}

// F13 v1: automation routes are authenticated (R1), create+list+fire work,
// and a manual fire enqueues a dispatch task through the shared choke point.
func TestAutomationRoutesRequireAuthAndFire(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	store := automation.NewInMemoryAutomationStore()
	enq := &fakeDispatchEnqueuer{}
	router.RegisterAutomationRoutes(router.NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, store, enq, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/automations", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list must be 401 (R1), got %d", resp.StatusCode)
	}

	tok := testToken(t, idp)
	body, _ := json.Marshal(map[string]any{"workspace_id": "ws_x", "prompt": "daily hello", "interval_seconds": 60})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/automations", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if resp2.StatusCode != http.StatusCreated {
		body2, _ := io.ReadAll(resp2.Body)
		t.Fatalf("create must be 201, got %d body %s", resp2.StatusCode, body2)
	}
	var created automation.Automation
	_ = json.NewDecoder(resp2.Body).Decode(&created)

	// Non-admin cannot manually fire (F19-F5).
	req3NonAdmin := httptest.NewRequest(http.MethodPost, "/api/v1/automations/"+created.ID+"/fire", nil)
	req3NonAdmin.Header.Set("Authorization", "Bearer "+tok)
	resp3NonAdmin, err := app.Test(req3NonAdmin)
	if err != nil {
		t.Fatalf("fire non-admin: %v", err)
	}
	if resp3NonAdmin.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin fire must be 403, got %d", resp3NonAdmin.StatusCode)
	}

	adminTok, err := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_x", "ws_dispatch"},
		Flags: []string{"admin"}, DisplayName: "admin",
	})
	if err != nil {
		t.Fatalf("issue admin token: %v", err)
	}
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/automations/"+created.ID+"/fire", nil)
	req3.Header.Set("Authorization", "Bearer "+adminTok)
	resp3, err := app.Test(req3)
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	var fired struct {
		Fired int `json:"fired"`
	}
	_ = json.NewDecoder(resp3.Body).Decode(&fired)
	if fired.Fired != 1 || len(enq.tasks) != 1 {
		t.Fatalf("manual fire must enqueue exactly one dispatch task, got fired=%d tasks=%d", fired.Fired, len(enq.tasks))
	}
	if enq.tasks[0].Prompt != "daily hello" || enq.tasks[0].WorkspaceID != "ws_x" {
		t.Fatalf("fire must dispatch the template: %+v", enq.tasks[0])
	}

	req4 := httptest.NewRequest(http.MethodGet, "/api/v1/automations", nil)
	req4.Header.Set("Authorization", "Bearer "+tok)
	resp4, err := app.Test(req4)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("list must be 200, got %d", resp4.StatusCode)
	}
}
