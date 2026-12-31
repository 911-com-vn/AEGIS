package router

import (
	"context"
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

func TestAnomalyRoute_RequiresAdminAndSetsNoStore(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterAnomalyRoutes(api, func(_ context.Context) cluster.AnomalyReport {
		return cluster.AnomalyReport{
			Severity:    cluster.AnomalySeverityWarn,
			Count:       1,
			Items:       []cluster.AnomalyItem{{Kind: "burn_rate_high", Severity: cluster.AnomalySeverityWarn, Title: "High burn"}},
			EvaluatedAt: time.Unix(1_800_000_000, 0).UTC(),
		}
	})

	lowTok, err := idp.Issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	admTok, err := idp.Issue(auth.Principal{ID: "usr_adm", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}, Flags: []string{authz.AdminFlag}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}

	reqLow := httptest.NewRequest(http.MethodGet, "/api/v1/system/anomalies", nil)
	reqLow.Header.Set("Authorization", "Bearer "+lowTok)
	respLow, err := app.Test(reqLow)
	if err != nil {
		t.Fatal(err)
	}
	if respLow.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", respLow.StatusCode)
	}

	reqAdm := httptest.NewRequest(http.MethodGet, "/api/v1/system/anomalies", nil)
	reqAdm.Header.Set("Authorization", "Bearer "+admTok)
	respAdm, err := app.Test(reqAdm)
	if err != nil {
		t.Fatal(err)
	}
	if respAdm.StatusCode != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", respAdm.StatusCode)
	}
	if cc := respAdm.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var got cluster.AnomalyReport
	if err := json.NewDecoder(respAdm.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 1 || got.Severity != cluster.AnomalySeverityWarn {
		t.Fatalf("unexpected report: %+v", got)
	}
}
