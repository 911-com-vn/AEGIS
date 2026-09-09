// S7 — agent principal cannot approve risk >= write.shared.
package authz_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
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

// P1-C4: in-memory Update for tests.
func (s *s7Store) Update(_ context.Context, a capability.Approval) error {
	s.items[a.ID] = a
	return nil
}

func seedS7Approval() *s7Store {
	st := &s7Store{items: map[string]capability.Approval{}}
	ap := capability.Approval{
		ID: "apr_s7", WorkspaceID: "ws_test", PrincipalID: "usr_alice",
		RiskClass: capability.RiskWriteShared, State: capability.ApprovalPending,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(1 * time.Hour),
	}
	st.items[ap.ID] = ap
	return st
}

// newS7App mounts auth.RequireBearerHandler BEFORE the approval routes
// so the verified principal is on ctx; this is the only safe path
// after P0-C1 + P0-C3 (no more client-controlled header fallbacks).
func newS7App() (*fiber.App, *auth.MockProvider) {
	idp := auth.NewMockProvider(
		[]byte("test-secret-key-32-bytes-long!!"),
		"test-issuer",
		"aegis-test",
	)
	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	router.RegisterApprovalRoutesWithDeps(api, seedS7Approval(), nil, nil, nil, audit.NoopLedger{})
	return app, idp
}

func TestAgentCannotApproveWriteShared(t *testing.T) {
	app, idp := newS7App()
	// P0-C3: agent is rejected by AuthorizeDecision's KindAgent check
	// BEFORE the S7 risk-class gate runs. (Both gates exist; C3 is
	// upstream of S7 because an agent should never reach risk checks.)
	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID:         "agt_007",
		Kind:       auth.KindAgent,
		Workspaces: []string{"ws_test"},
	}, []string{"agent.read"})

	body := []byte(`{"decision":"approve","reason":"robot says ok"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_s7/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("S7: agent approved write.shared, status=%d body=%s", resp.StatusCode, b)
	}
}

func TestHumanCanApproveWriteShared(t *testing.T) {
	// Sanity: a human principal (not the requester, in the workspace)
	// without the special flag must still be able to approve.
	app, idp := newS7App()
	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID:         "usr_bob",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_test"},
	}, []string{"agent.read"})

	body := []byte(`{"decision":"approve","reason":"human ok"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_s7/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
		t.Fatalf("human expected 200/409, got %d body=%s", resp.StatusCode, b)
	}
}
