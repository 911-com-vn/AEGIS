package routeadapter

import (
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace/webhooks"
)

func TestCreateWebhookRejectsPlaintextSecretRef(t *testing.T) {
	b := &Backend{Webhooks: webhooks.NewMemoryStore()}
	_, err := b.CreateWebhook(t.Context(), router.F21OutboundWebhook{
		WorkspaceID: "ws_1",
		TargetURL:   "https://hooks.example.com/aegis",
		EventTypes:  []string{"db.record.updated"},
		SecretRef:   "raw_plaintext_secret",
		Enabled:     true,
		CreatedBy:   "usr_1",
	})
	if !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for plaintext secret_ref, got %v", err)
	}

	okRow, err := b.CreateWebhook(t.Context(), router.F21OutboundWebhook{
		WorkspaceID: "ws_1",
		TargetURL:   "https://hooks.example.com/aegis",
		EventTypes:  []string{"db.record.updated"},
		SecretRef:   "vault:hooks/demo",
		Enabled:     true,
		CreatedBy:   "usr_1",
	})
	if err != nil || okRow.ID == "" {
		t.Fatalf("expected vault: secret_ref to succeed, got row=%+v err=%v", okRow, err)
	}
}

func TestPrincipalForSetsWorkspaceMemberFlag(t *testing.T) {
	p := principalFor("ws_1", "usr_alice")
	if p.ID != "usr_alice" || len(p.Flags) == 0 || p.Flags[0] != "workspace_member" {
		t.Fatalf("unexpected principal: %+v", p)
	}
}
