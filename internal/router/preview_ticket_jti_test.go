package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestPreviewTicketSingleUseAndRevoke(t *testing.T) {
	SetPreviewTicketSecret([]byte("preview-jti-test-secret-32-bytes"))
	store := NewMemoryPreviewTicketStore()
	SetPreviewTicketStore(store)
	defer SetPreviewTicketStore(nil)

	now := time.Now().UTC()
	tok, _, err := IssuePreviewTicket("art_1", "usr_1", "ws_1", 2*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := VerifyPreviewTicket(tok, "art_1", now)
	if err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("preview-jti-idp-secret-32-bytes!"), "iss", "aud")
	p := app.Group("/preview", previewTicketOrBearerMiddleware(idp, func() time.Time { return now }))
	p.Get("/:art_id/", func(c fiber.Ctx) error { return c.SendString("ok") })

	// First ?ticket= redemption succeeds (302 sets cookie).
	req1 := httptest.NewRequest(http.MethodGet, "/preview/art_1/?ticket="+tok, nil)
	resp1, err := app.Test(req1)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusFound {
		t.Fatalf("first redemption = %d, want 302", resp1.StatusCode)
	}

	// Second ?ticket= redemption of same JTI must be rejected (401).
	req2 := httptest.NewRequest(http.MethodGet, "/preview/art_1/?ticket="+tok, nil)
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed ticket = %d, want 401", resp2.StatusCode)
	}

	// Revoking a ticket rejects even cookie usage.
	if err := store.Revoke(context.Background(), claims.JTI, time.Minute); err != nil {
		t.Fatal(err)
	}
	req3 := httptest.NewRequest(http.MethodGet, "/preview/art_1/", nil)
	req3.AddCookie(&http.Cookie{Name: PreviewTicketCookieName, Value: tok})
	resp3, err := app.Test(req3)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked cookie = %d, want 401", resp3.StatusCode)
	}
}
