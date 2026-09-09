// tests/authz/decision_persists_test.go — P1-C4 regression guard.
//
// Before P1-C4, the approval decision endpoint mutated a local copy
// of the approval and discarded it on return — the store never saw
// the transition. This test asserts that AFTER a decision, a follow-up
// GET returns the NEW state.
package authz_test

import (
	"bytes"
	"context"
	"encoding/json"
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

type persistStore struct{ items map[string]capability.Approval }

func (s *persistStore) Create(_ context.Context, a capability.Approval) error { s.items[a.ID] = a; return nil }
func (s *persistStore) Get(_ context.Context, id string) (capability.Approval, error) {
	a, ok := s.items[id]
	if !ok { return capability.Approval{}, fiber.NewError(404, "not found") }
	return a, nil
}
func (s *persistStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}
func (s *persistStore) Update(_ context.Context, a capability.Approval) error {
	s.items[a.ID] = a
	return nil
}

func newPersistApp() (*fiber.App, *auth.MockProvider, *persistStore) {
	idp := auth.NewMockProvider(
		[]byte("test-secret-key-32-bytes-long!!"),
		"test-issuer",
		"aegis-test",
	)
	app := fiber.New()
	store := &persistStore{items: map[string]capability.Approval{}}
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	router.RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, audit.NoopLedger{})
	return app, idp, store
}

func TestDecisionPersistsAcrossReads(t *testing.T) {
	app, idp, store := newPersistApp()
	// Create an approval as usr_alice.
	created := capability.Approval{
		ID:          "apr_persist",
		PrincipalID: "usr_alice",
		WorkspaceID: "ws_x",
		Action:      "deploy",
		RiskClass:   capability.RiskRead,
		State:       capability.ApprovalPending,
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	if err := store.Create(context.Background(), created); err != nil { t.Fatal(err) }

	// usr_bob (in ws_x) approves via the API.
	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_x"},
	}, nil)
	body := []byte(`{"decision":"approve","reason":"looks good"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_persist/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		bb, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(bb))
	}
	var body_out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body_out)

	// Now GET the approval and verify the transition persisted.
	got, err := store.Get(context.Background(), "apr_persist")
	if err != nil { t.Fatal(err) }
	if got.State != capability.ApprovalApproved {
		t.Errorf("state not persisted: got %s want approved", got.State)
	}
	if got.DecisionBy != "usr_bob" {
		t.Errorf("decision_by not persisted: got %s want usr_bob", got.DecisionBy)
	}
}

func TestDenyPersistsAcrossReads(t *testing.T) {
	app, idp, store := newPersistApp()
	created := capability.Approval{
		ID:          "apr_deny",
		PrincipalID: "usr_alice",
		WorkspaceID: "ws_x",
		Action:      "deploy",
		RiskClass:   capability.RiskRead,
		State:       capability.ApprovalPending,
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	if err := store.Create(context.Background(), created); err != nil { t.Fatal(err) }

	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_x"},
	}, nil)
	body := []byte(`{"decision":"deny","reason":"not yet"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_deny/decision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	got, _ := store.Get(context.Background(), "apr_deny")
	if got.State != capability.ApprovalDenied {
		t.Errorf("state not persisted: got %s want denied", got.State)
	}
}
