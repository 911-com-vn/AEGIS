package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func TestBurstRoutes_RequiresAdminAndReturnsStatus(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterBurstRoutes(api, nil)

	lowTok, _ := idp.Issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman, ExpiresAt: time.Now().Add(time.Hour)})
	admTok, _ := idp.Issue(auth.Principal{ID: "usr_adm", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}, ExpiresAt: time.Now().Add(time.Hour)})

	reqLow := httptest.NewRequest(http.MethodGet, "/api/v1/system/burst", nil)
	reqLow.Header.Set("Authorization", "Bearer "+lowTok)
	respLow, err := app.Test(reqLow)
	if err != nil || respLow.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %v err=%v", respLow.StatusCode, err)
	}

	reqAdm := httptest.NewRequest(http.MethodGet, "/api/v1/system/burst", nil)
	reqAdm.Header.Set("Authorization", "Bearer "+admTok)
	respAdm, err := app.Test(reqAdm)
	if err != nil || respAdm.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %v err=%v", respAdm.StatusCode, err)
	}
	if cc := respAdm.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var got cluster.BurstStatus
	if err := json.NewDecoder(respAdm.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Enabled || got.Provider != "none" {
		t.Fatalf("expected disabled/none burst status, got %+v", got)
	}
}
