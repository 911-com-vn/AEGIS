package approval

import (
	"context"
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestWebhookReceiverRejectsMissingSignature(t *testing.T) {
	v := NewWebhookVerifier([]byte("test-secret"))
	app := fiber.New()
	RegisterWebhookReceiver(app, v, nil, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "k1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("missing sig: got %d want 401", resp.StatusCode)
	}
}

func TestWebhookReceiverRejectsBadSignature(t *testing.T) {
	v := NewWebhookVerifier([]byte("test-secret"))
	app := fiber.New()
	RegisterWebhookReceiver(app, v, nil, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AEGIS-Signature", "v1=deadbeef")
	req.Header.Set("Idempotency-Key", "k1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad sig: got %d want 401", resp.StatusCode)
	}
}

func TestWebhookReceiverRejectsMissingIdempotencyKey(t *testing.T) {
	v := NewWebhookVerifier([]byte("test-secret"))
	app := fiber.New()
	RegisterWebhookReceiver(app, v, nil, nil, nil)
	body := []byte(`{"decision":"approve","id":"apr_1"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AEGIS-Signature", v.Sign(body))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing idem: got %d want 400", resp.StatusCode)
	}
}

func acceptDispatch(context.Context, []byte) error { return nil }

func TestWebhookReceiverNilDispatchIsNotAccepted(t *testing.T) {
	v := NewWebhookVerifier([]byte("test-secret"))
	idem := NewInMemoryStore(time.Hour)
	app := fiber.New()
	RegisterWebhookReceiver(app, v, idem, nil, nil)
	body := []byte(`{"decision":"approve","id":"apr_1"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader(body))
	req.Header.Set("X-AEGIS-Signature", v.Sign(body))
	req.Header.Set("Idempotency-Key", "k-nil")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("nil dispatch: got %d want 501", resp.StatusCode)
	}
	if _, _, ok := idem.Get(context.Background(), "k-nil"); ok {
		t.Error("undelivered decision was cached; a retry after wiring dispatch would be swallowed")
	}
}

func TestWebhookReceiverValidSignature(t *testing.T) {
	secret := []byte("test-secret")
	v := NewWebhookVerifier(secret)
	body := []byte(`{"decision":"approve","id":"apr_1"}`)
	app := fiber.New()
	RegisterWebhookReceiver(app, v, nil, nil, acceptDispatch)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AEGIS-Signature", v.Sign(body))
	req.Header.Set("Idempotency-Key", "k1")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Errorf("valid sig: got %d want 2xx", resp.StatusCode)
	}
}

func TestWebhookReceiverIdempotencyReplay(t *testing.T) {
	secret := []byte("test-secret")
	v := NewWebhookVerifier(secret)
	idem := NewInMemoryStore(1 * time.Hour)
	body := []byte(`{"decision":"approve","id":"apr_2"}`)
	app := fiber.New()
	RegisterWebhookReceiver(app, v, idem, nil, acceptDispatch)

	// First call: cache miss → 202.
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-AEGIS-Signature", v.Sign(body))
	req1.Header.Set("Idempotency-Key", "shared-key")
	resp1, err := app.Test(req1)
	if err != nil {
		t.Fatalf("first app.Test: %v", err)
	}
	resp1.Body.Close()
	firstStatus := resp1.StatusCode

	// Second call: cache hit → 202 with the SAME cached response.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals", bytes.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-AEGIS-Signature", v.Sign(body))
	req2.Header.Set("Idempotency-Key", "shared-key")
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("second app.Test: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != firstStatus {
		t.Errorf("replay status: got %d want %d", resp2.StatusCode, firstStatus)
	}
}
