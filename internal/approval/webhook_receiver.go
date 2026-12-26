// Package approval — Webhook receiver (F5 Task 5, design D1/D2/D6)
//
// HTTP POST /api/v1/webhooks/approvals receives approval decisions from
// external receivers (PagerDuty, Slack, custom). Pipeline:
//
//   1. Read raw body (we hash it before parsing).
//   2. Verify X-AEGIS-Signature: v1=<hex(HMAC-SHA256(secret, body))>.
//   3. Require Idempotency-Key header; replay returns cached (body, status).
//   4. On cache miss, invoke dispatcher (F4 state machine).
//   5. Cache the response; append audit event; reply 202.
package approval

import (
	"context"
	"crypto/subtle"

	"github.com/aegis/aegis/internal/audit"
	"github.com/gofiber/fiber/v3"
)

// RegisterWebhookReceiver mounts POST /api/v1/webhooks/approvals on the
// supplied Fiber app. idem/ledger may be nil (step skipped, dev mode). With a
// nil dispatch, correctly signed requests get 501.
func RegisterWebhookReceiver(app *fiber.App, verifier *WebhookVerifier, idem IdempotencyStore, ledger audit.Ledger, dispatch func(ctx context.Context, body []byte) error) {
	app.Post("/api/v1/webhooks/approvals", func(c fiber.Ctx) error {
		sig := c.Get("X-AEGIS-Signature")
		if sig == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing signature"})
		}
		body := c.Body()
		if !verifier.Verify(body, sig) {
			// constant-time comparison used inside Verify; this branch
			// is just the user-visible rejection. subtle reference keeps
			// the path auditable for future use.
			_ = subtle.ConstantTimeCompare
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "bad signature"})
		}
		key := c.Get("Idempotency-Key")
		if key == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "missing Idempotency-Key"})
		}
		if idem != nil {
			if cached, status, ok := idem.Get(c.Context(), key); ok {
				return c.Status(status).Send(cached)
			}
		}
		// Never acknowledge a decision nothing will act on: a 202 here would tell
		// the sender the approval was decided while it stays pending.
		if dispatch == nil {
			return c.Status(fiber.StatusNotImplemented).JSON(fiber.Map{
				"error": "approval webhook decisions are not configured",
				"code":  "approval.webhook_dispatch_unconfigured",
			})
		}
		if err := dispatch(c.Context(), body); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "dispatch"})
		}
		resp := []byte(`{"status":"accepted"}`)
		if idem != nil {
			_ = idem.Put(c.Context(), key, resp, fiber.StatusAccepted)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: "ws_default",
				PrincipalID: "usr_webhook",
				Action:      "approval.webhook.received",
				Outcome:     "ok",
			})
		}
		return c.Status(fiber.StatusAccepted).Send(resp)
	})
}
