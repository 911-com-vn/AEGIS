package router

import (
	"errors"
	"net/http"

	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

// SteerTurnMixResult captures the post-steer authority state after applying
// Least-Trusted Turn Mixing and monotonic origin taint propagation (M3.1).
type SteerTurnMixResult struct {
	EffectiveScopes []string
	OriginTaint     []string
	TrustTier       authz.TrustTier
}

// ApplySteerTurnMixing computes the downgraded turn scopes, monotonically
// merged origin taint, and least-trusted tier whenever a steer or follow-up
// message arrives on an open run.
func ApplySteerTurnMixing(
	currentScopes, senderScopes []string,
	currentTaint, incomingTaint []string,
	currentTier, senderTier authz.TrustTier,
) SteerTurnMixResult {
	return SteerTurnMixResult{
		EffectiveScopes: authz.MixTurnScopes(currentScopes, senderScopes),
		OriginTaint:     authz.MergeOriginTaint(currentTaint, incomingTaint),
		TrustTier:       authz.LeastTrustedTier(currentTier, senderTier),
	}
}

// QuarantineHTTPStatus maps M3.1 quarantine errors to their canonical HTTP
// status codes (403 for low_trust_review write to standard, 409 for anti-mix).
func QuarantineHTTPStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if errors.Is(err, authz.ErrTrustTierMixConflict) {
		return http.StatusConflict
	}
	if errors.Is(err, authz.ErrLowTrustWriteForbidden) || errors.Is(err, authz.ErrTaintClearApprovalRequired) {
		return http.StatusForbidden
	}
	return http.StatusForbidden
}

// RequireStandardWriteTrust rejects requests carrying X-Aegis-Trust-Tier:
// low_trust_review when targeting a standard workspace write endpoint (403).
func RequireStandardWriteTrust(c fiber.Ctx) error {
	raw := c.Get("X-Aegis-Trust-Tier")
	if raw == "" {
		return c.Next()
	}
	tier := authz.TrustTier(raw)
	if err := authz.CheckQuarantineWrite(tier, authz.TrustTierStandard); err != nil {
		return c.Status(QuarantineHTTPStatus(err)).JSON(fiber.Map{
			"error":      "low_trust_review_quarantine",
			"detail":     err.Error(),
			"trust_tier": raw,
		})
	}
	return c.Next()
}
