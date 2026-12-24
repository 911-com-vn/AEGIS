package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

func TestSystemWiringRoutesCapabilitiesAndPricing(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-wiring-secret-32-bytes-long!"), "iss", "aud")
	tok, _ := idp.Issue(auth.Principal{ID: "u1", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, ExpiresAt: time.Now().Add(time.Hour)})
	fq, _ := queue.NewFollowupQueue("")
	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{
		Followups:      fq,
		ApprovalCards:  approval.NewCardStateStore(),
		AutoPolicy:     approval.NewAutomationPolicyStore(""),
		MCPAccess:      NewMCPAccessStore(),
		OAuthProxy:     NewOAuthProxyStore(),
		WebhookHistory: automation.NewWebhookCallHistory(10),
		ReleasePolicy:  config.NewReleaseAssetPolicy(),
		PluginConsent:  NewPluginConsentStore(),
		Notifications:  approval.NewNotificationRegistry(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("capabilities status=%v err=%v", resp.StatusCode, err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body["followup_wired"] != true || body["auto_policy_wired"] != true {
		t.Fatalf("expected wired flags true, got %+v", body)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/models/pricing", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("pricing status=%v err=%v", resp2.StatusCode, err)
	}

	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/automations/calendar-preview?expr=0+*+*+*+*&count=3", nil)
	req3.Header.Set("Authorization", "Bearer "+tok)
	resp3, err := app.Test(req3)
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("calendar status=%v err=%v", resp3.StatusCode, err)
	}
}
