package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

type fakeSearchInbox struct{}

func (fakeSearchInbox) Search(_ context.Context, _ string, _ int) ([]SearchHit, error) {
	return []SearchHit{
		{Kind: "work_item", ID: "wi_1", WorkspaceID: "ws_a", Title: "Billing fix", Href: "/admin/factories/fac_1"},
		{Kind: "work_item", ID: "wi_2", WorkspaceID: "ws_secret", Title: "Secret task", Href: "/admin/factories/fac_2"},
	}, nil
}

func (fakeSearchInbox) Inbox(_ context.Context, _ int) ([]OperatorInboxItem, error) {
	return []OperatorInboxItem{
		{Kind: "work_item_awaiting_gate", ID: "wi_1", WorkspaceID: "ws_a", Title: "Gate review", Urgency: "high", ActionLabel: "Review gate", Href: "/admin/factories/fac_1"},
		{Kind: "work_item_blocked", ID: "wi_2", WorkspaceID: "ws_secret", Title: "Other ws", Urgency: "normal", ActionLabel: "Inspect", Href: "/admin/factories/fac_2"},
	}, nil
}

func TestSearchAndInboxRoutes_WorkspaceScoped(t *testing.T) {
	idp := auth.NewMockProvider([]byte("search-inbox-test-secret-32bytes"), "iss", "aud")
	app := fiber.New()
	RegisterSearchAndInboxRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), fakeSearchInbox{})
	tok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/search?q=billing", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("search failed: err=%v status=%d", err, resp.StatusCode)
	}
	var sr struct{ Items []SearchHit `json:"items"` }
	_ = json.NewDecoder(resp.Body).Decode(&sr)
	resp.Body.Close()
	if len(sr.Items) != 1 || sr.Items[0].ID != "wi_1" {
		t.Fatalf("expected only ws_a hit, got %+v", sr.Items)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/inbox", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("inbox failed: err=%v status=%d", err, resp2.StatusCode)
	}
	var ir struct {
		Total int                 `json:"total"`
		Items []OperatorInboxItem `json:"items"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&ir)
	resp2.Body.Close()
	if ir.Total != 1 || ir.Items[0].ID != "wi_1" {
		t.Fatalf("expected only ws_a inbox item, got %+v", ir)
	}
}
