package approval

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	maxDecisionBody   = 16 << 10
	maxDecisionReason = 2000
)

// ExternalDecision is the signed body of a decision webhook.
type ExternalDecision struct {
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Reason     string `json:"reason"`
	// Actor is who pressed the button in the external system. It is not
	// verified and is only recorded.
	Actor string `json:"actor"`
}

// DecisionApplier records one authenticated decision and writes the response.
type DecisionApplier func(c fiber.Ctx, d ExternalDecider, in ExternalDecision) error

// RegisterDecisionWebhook mounts POST /api/v1/webhooks/approvals/:decider_id.
// It must be registered before the bearer group: the signature is the
// authentication. An unknown decider, a bad signature and a stale timestamp get
// the same 401.
func RegisterDecisionWebhook(app *fiber.App, deciders map[string]ExternalDecider, now func() time.Time, apply DecisionApplier) {
	if now == nil {
		now = time.Now
	}
	unauthorized := func(c fiber.Ctx) error {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "webhook_unverified"})
	}
	app.Post("/api/v1/webhooks/approvals", unauthorized)
	app.Post("/api/v1/webhooks/approvals/:decider_id", func(c fiber.Ctx) error {
		d, ok := deciders[c.Params("decider_id")]
		body := c.Body()
		if len(body) > maxDecisionBody {
			return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "payload_too_large"})
		}
		if !ok || !d.Verify(c.Get("X-AEGIS-Timestamp"), c.Get("X-AEGIS-Signature"), body, now()) {
			return unauthorized(c)
		}
		var in ExternalDecision
		if err := json.Unmarshal(body, &in); err != nil || in.ApprovalID == "" ||
			(in.Decision != ExternalApprove && in.Decision != ExternalDeny) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "body needs approval_id and decision approve|deny"})
		}
		in.Reason, in.Actor = clip(in.Reason, maxDecisionReason), clip(in.Actor, 200)
		if apply == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "approvals unavailable"})
		}
		return apply(c, d, in)
	})
}

func clip(s string, max int) string {
	if len(s) > max {
		s = s[:max]
	}
	return strings.ToValidUTF8(s, "")
}
