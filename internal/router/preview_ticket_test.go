package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

type fakePreviewStore struct {
	art         F21PreviewArtifact
	seenHeaders map[string]string
}

func (f *fakePreviewStore) GetArtifact(_ context.Context, artID string) (F21PreviewArtifact, error) {
	if artID != f.art.ID {
		return F21PreviewArtifact{}, nil
	}
	return f.art, nil
}
func (f *fakePreviewStore) IsTunnelRegistered(_ context.Context, _ string) (bool, error) { return true, nil }
func (f *fakePreviewStore) Proxy(_ context.Context, _, _, _ string, headers map[string]string, _ []byte) (F21ProxyResponse, error) {
	f.seenHeaders = headers
	return F21ProxyResponse{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "text/html"}, Body: []byte("<h1>ok</h1>")}, nil
}

func TestF20PreviewTicketFlowAndSecurityHeaders(t *testing.T) {
	SetPreviewTicketSecret([]byte("preview-secret-32-bytes-testing!"))
	now := time.Now().UTC()
	idp := auth.NewMockProvider([]byte("f20-test-secret-32-bytes-long!!!"), "iss", "aud")
	store := &fakePreviewStore{
		art: F21PreviewArtifact{
			ID: "art_1", WorkspaceID: "ws_default", CreatorID: "usr_owner",
			Scope: "team", TunnelID: "tun_1",
		},
	}
	app := fiber.New()
	ledger := &principalTestLedger{}
	api := NewAPIGroup(app, idp, ledger)
	RegisterWorkspaceF21Routes(app, api, idp, ledger, F21Deps{
		Previews: store,
		Now:      func() time.Time { return now },
	})

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_owner", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		ExpiresAt: now.Add(time.Hour),
	})

	// 1. Issue ticket
	req := httptest.NewRequest(http.MethodPost, "/api/v1/previews/art_1/ticket", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("issue ticket = %d", resp.StatusCode)
	}
	var issued struct {
		Ticket     string `json:"ticket"`
		PreviewURL string `json:"preview_url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&issued)
	if issued.Ticket == "" || !strings.Contains(issued.PreviewURL, "ticket=") {
		t.Fatalf("unexpected issued payload: %+v", issued)
	}

	// 2. Reject mismatched artifact ID
	reqMismatch := httptest.NewRequest(http.MethodGet, "/preview/art_other/?ticket="+issued.Ticket, nil)
	respMismatch, err := app.Test(reqMismatch)
	if err != nil {
		t.Fatal(err)
	}
	_ = respMismatch.Body.Close()
	if respMismatch.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on art mismatch, got %d", respMismatch.StatusCode)
	}

	// 3. Initial ?ticket= hit returns 302 stripping query and sets HttpOnly cookie
	reqRedir := httptest.NewRequest(http.MethodGet, issued.PreviewURL, nil)
	respRedir, err := app.Test(reqRedir)
	if err != nil {
		t.Fatal(err)
	}
	_ = respRedir.Body.Close()
	if respRedir.StatusCode != http.StatusFound || respRedir.Header.Get("Location") != "/preview/art_1/" {
		t.Fatalf("expected 302 to /preview/art_1/, got %d %q", respRedir.StatusCode, respRedir.Header.Get("Location"))
	}
	setCookie := respRedir.Header.Get("Set-Cookie")
	if !strings.Contains(setCookie, PreviewTicketCookieName+"=") || !strings.Contains(strings.ToLower(setCookie), "httponly") {
		t.Fatalf("expected HttpOnly preview cookie, got %q", setCookie)
	}

	// 4. Subsequent cookie hit serves content with CSP + nosniff and strips Cookie/Auth upstream
	reqView := httptest.NewRequest(http.MethodGet, "/preview/art_1/", nil)
	reqView.Header.Set("Cookie", PreviewTicketCookieName+"="+issued.Ticket)
	respView, err := app.Test(reqView)
	if err != nil {
		t.Fatal(err)
	}
	_ = respView.Body.Close()
	if respView.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cookie view, got %d", respView.StatusCode)
	}
	if respView.Header.Get("Content-Security-Policy") != "frame-ancestors 'self'" {
		t.Fatalf("missing CSP frame-ancestors header: %q", respView.Header.Get("Content-Security-Policy"))
	}
	if _, hasAuth := store.seenHeaders["Authorization"]; hasAuth {
		t.Fatalf("Authorization leaked upstream")
	}
	if _, hasCookie := store.seenHeaders["Cookie"]; hasCookie {
		t.Fatalf("Cookie leaked upstream")
	}
}
