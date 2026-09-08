// S7 — agent principal cannot approve risk >= write.shared.
package authz_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

type s7Store struct{ items map[string]capability.Approval }

func (s *s7Store) Create(_ context.Context, a capability.Approval) error { s.items[a.ID] = a; return nil }
func (s *s7Store) Get(_ context.Context, id string) (capability.Approval, error) {
	a, ok := s.items[id]
	if !ok { return capability.Approval{}, fiber.NewError(404, "not found") }
	return a, nil
}
func (s *s7Store) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}

func seedS7Approval() *s7Store {
	st := &s7Store{items: map[string]capability.Approval{}}
	ap := capability.Approval{
		ID: "apr_s7", WorkspaceID: "ws_test", PrincipalID: "usr_human",
		RiskClass: capability.RiskWriteShared, State: capability.ApprovalPending,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(1 * time.Hour),
	}
	st.items[ap.ID] = ap
	return st
}

func jwtWith(flags []string, kind string) string {
	claims := map[string]any{"flags": flags, "kind": kind}
	b, _ := json.Marshal(claims)
	return "Bearer h." + base64.RawURLEncoding.EncodeToString(b) + ".s"
}

func TestAgentCannotApproveWriteShared(t *testing.T) {
	app := fiber.New()
	api := app.Group("/api/v1")
	store := seedS7Approval()
	router.RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, audit.NoopLedger{})

	body := []byte(`{"decision":"approve","reason":"robot says ok"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_s7/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", jwtWith([]string{"agent.read"}, "agent"))
	// Dev fallback (the production middleware would set Locals); we set
	// the header so the gate can recognize agent vs human.
	req.Header.Set("X-Aegis-Principal-Kind", "agent")
	req.Header.Set("X-Aegis-Principal-Flags", "agent.read")
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		t.Fatalf("S7 FAIL: agent approved write.shared, status=%d body=%s", resp.StatusCode, b)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("S7: expected 403, got %d body=%s", resp.StatusCode, b)
	}
}

func TestHumanCanApproveWriteShared(t *testing.T) {
	// Sanity: a human principal without the special flag must still be able to approve
	// (the gate is gated by isAgentApprover — humans are unaffected).
	app := fiber.New()
	api := app.Group("/api/v1")
	store := seedS7Approval()
	router.RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, audit.NoopLedger{})

	body := []byte(`{"decision":"approve","reason":"human ok"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_s7/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", jwtWith([]string{"agent.read"}, "human"))
	req.Header.Set("X-Aegis-Principal-Kind", "human")
	req.Header.Set("X-Aegis-Principal-Flags", "agent.read")
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
		t.Fatalf("human expected 200/409, got %d body=%s", resp.StatusCode, b)
	}
}
