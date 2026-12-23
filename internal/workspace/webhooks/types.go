// Package webhooks implements F21 Outbound Webhook subscriptions (§5.4):
// HMAC-SHA256 X-AEGIS-Signature: v1=<hex>, 5-attempt exponential backoff,
// SSRF guard and payload redaction through internal/redact.
package webhooks

import (
	"context"
	"errors"
	"net/http"
	"time"
)

const (
	SignatureHeader = "X-AEGIS-Signature"
	DeliveryHeader  = "X-AEGIS-Delivery"
	EventHeader     = "X-AEGIS-Event"
	MaxAttempts     = 5
)

var (
	ErrNotFound        = errors.New("webhook_not_found")
	ErrForbidden       = errors.New("webhook.forbidden")
	ErrInvalidInput    = errors.New("webhook.invalid_input")
	ErrSSRFBlocked     = errors.New("ssrf_blocked")
	ErrSecretMissing   = errors.New("webhook.secret_unconfigured")
)

// Webhook mirrors 0023.outbound_webhooks. SecretRef is internal only.
type Webhook struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	TargetURL   string    `json:"target_url"`
	EventTypes  []string  `json:"event_types"`
	SecretRef   string    `json:"-"`
	Enabled     bool      `json:"enabled"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

// WebhookDTO never exposes secret_ref or secret values.
type WebhookDTO struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	TargetURL   string    `json:"target_url"`
	EventTypes  []string  `json:"event_types"`
	HasSecret   bool      `json:"has_secret"`
	Enabled     bool      `json:"enabled"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

func (w Webhook) DTO() WebhookDTO {
	return WebhookDTO{
		ID: w.ID, WorkspaceID: w.WorkspaceID, TargetURL: w.TargetURL,
		EventTypes: append([]string(nil), w.EventTypes...), HasSecret: w.SecretRef != "",
		Enabled: w.Enabled, CreatedBy: w.CreatedBy, CreatedAt: w.CreatedAt,
	}
}

// Event is one outbound event to fan out.
type Event struct {
	WorkspaceID string         `json:"workspace_id"`
	Type        string         `json:"type"`
	DeliveryID  string         `json:"delivery_id"`
	Payload     map[string]any `json:"payload"`
}

// DeliveryResult reports one webhook delivery attempt sequence.
type DeliveryResult struct {
	WebhookID  string        `json:"webhook_id"`
	EventType  string        `json:"event_type"`
	OK         bool          `json:"ok"`
	Attempts   int           `json:"attempts"`
	StatusCode int           `json:"status_code,omitempty"`
	LastError  string        `json:"last_error,omitempty"`
	Backoffs   []time.Duration `json:"backoffs,omitempty"`
}

// Store is implemented by MemoryStore and PostgresStore.
type Store interface {
	Create(ctx context.Context, w Webhook) error
	Get(ctx context.Context, workspaceID, id string) (Webhook, error)
	List(ctx context.Context, workspaceID string) ([]Webhook, error)
	SetEnabled(ctx context.Context, workspaceID, id string, enabled bool) error
	Delete(ctx context.Context, workspaceID, id string) error
}

// SecretLookup resolves secret_ref to signing bytes (vault/env/KMS).
type SecretLookup interface {
	Lookup(ctx context.Context, secretRef string) ([]byte, error)
}

// HTTPDoer is the subset of http.Client used for delivery.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}
