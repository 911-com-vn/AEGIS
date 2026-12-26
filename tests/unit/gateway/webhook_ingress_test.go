package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/router"
)

type unusedDeliveryStore struct{ integration.DeliveryStore }

// Webhook senders authenticate with a signature and hold no bearer token.
// Registering these routes after the /api/v1 group puts them behind bearer
// auth, which answers 401 before the signature is ever checked. Only the
// assembled gateway shows that ordering.
func TestWebhooksAreNotBehindBearerAuth(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", "")
	app := gateway.NewApp(gateway.Config{
		ApprovalStore:    newInMemoryApprovalStore(),
		ApprovalDeciders: map[string]approval.ExternalDecider{"pager": {}},
		IntegrationWebhookDeps: &router.WebhookDeps{
			Store:    unusedDeliveryStore{},
			Registry: integration.NewRegistry(nil, nil),
			Secrets:  integration.NewSecretResolver("", ""),
		},
	})
	for path, want := range map[string]string{
		"/api/v1/webhooks/github":          "secret_unconfigured",
		"/api/v1/webhooks/approvals/pager": "webhook_unverified",
		"/api/v1/approvals":                "missing bearer token",
	} {
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(body), want) {
			t.Errorf("POST %s = %d %s, want %q", path, resp.StatusCode, body, want)
		}
	}
}
