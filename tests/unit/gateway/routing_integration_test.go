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
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// stubNotifier captures Send() calls for assertions.
type stubNotifier struct {
	msgs []capturedMsg
}

type capturedMsg struct {
	wsID, event string
	body        []byte
}

func (s *stubNotifier) Send(_ context.Context, wsID, event string, body []byte) error {
	s.msgs = append(s.msgs, capturedMsg{wsID: wsID, event: event, body: body})
	return nil
}

// stubIdem is the F5 IdempotencyStore stub — Put stamps a key; Get always
// misses (test only proves Put happens, replay semantics covered in
// approval/webhook_receiver_test.go).
type stubIdem struct {
	puts map[string]bool
}

func newStubIdem() *stubIdem { return &stubIdem{puts: map[string]bool{}} }
func (s *stubIdem) Put(_ context.Context, key string, _ []byte, _ int) error {
	s.puts[key] = true
	return nil
}
func (s *stubIdem) Get(_ context.Context, _ string) ([]byte, int, bool) { return nil, 0, false }

// TestApprovalCreateNotifiesApprover verifies the F5 wiring: POST create
// stores the approval, writes an idempotency record, AND fans out an
// "approval.pending" event to the Notifier (Email in this test).
func TestApprovalCreateNotifiesApprover(t *testing.T) {
	store := newInMemoryApprovalStore()
	n := &stubNotifier{}
	idem := newStubIdem()
	routing := &struct{}{} // placeholder; nil routing is the supported dev case
	_ = routing

	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(approvalTestIDP))
	router.RegisterApprovalRoutesWithDeps(api, store, idem, n, nil, audit.NoopLedger{})

	body, _ := json.Marshal(map[string]any{
		"action":       "deploy",
		"risk_class":   "destructive",
		"principal_id": "usr_test",
		"workspace_id": "ws_test",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+approvalTestToken(t))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "k1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status: got %d want 201, body: %s", resp.StatusCode, respBody)
	}
	if len(n.msgs) == 0 {
		t.Fatal("expected at least one notification on create")
	}
	if n.msgs[0].event != "approval.pending" {
		t.Errorf("event: got %q want approval.pending", n.msgs[0].event)
	}
	if n.msgs[0].wsID != "ws_test" {
		t.Errorf("wsID: got %q want ws_test", n.msgs[0].wsID)
	}
	if !idem.puts["usr_test\x00k1"] {
		t.Errorf("idempotency.Put for usr_test's k1 not called: %v", idem.puts)
	}
}

// TestApprovalCreateNilDepsIsNoOp confirms the F5 wiring is tolerating
// nil for every dependency (dev mode).
func TestApprovalCreateNilDepsIsNoOp(t *testing.T) {
	store := newInMemoryApprovalStore()
	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(approvalTestIDP))
	router.RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, audit.NoopLedger{})

	body, _ := json.Marshal(map[string]any{
		"action":       "noop",
		"risk_class":   "read",
		"principal_id": "usr_test",
		"workspace_id": "ws_test",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+approvalTestToken(t))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status: got %d want 201", resp.StatusCode)
	}
}
