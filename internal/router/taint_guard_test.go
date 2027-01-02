package router

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

func TestApplySteerTurnMixingDowngradesAuthority(t *testing.T) {
	res := ApplySteerTurnMixing(
		[]string{"repo:read", "repo:write", "factory:approve"},
		[]string{"repo:read"},
		[]string{"webhook:pr_fork"},
		[]string{"followup:external"},
		authz.TrustTierStandard,
		authz.TrustTierLowTrustReview,
	)
	if !reflect.DeepEqual(res.EffectiveScopes, []string{"repo:read"}) {
		t.Fatalf("EffectiveScopes = %v, want [repo:read]", res.EffectiveScopes)
	}
	if !reflect.DeepEqual(res.OriginTaint, []string{"followup:external", "webhook:pr_fork"}) {
		t.Fatalf("OriginTaint = %v", res.OriginTaint)
	}
	if res.TrustTier != authz.TrustTierLowTrustReview {
		t.Fatalf("TrustTier = %q, want low_trust_review", res.TrustTier)
	}
}

func TestRequireStandardWriteTrustReturns403ForQuarantinedTier(t *testing.T) {
	app := fiber.New()
	app.Post("/api/v1/standard-write", RequireStandardWriteTrust, func(c fiber.Ctx) error {
		return c.SendStatus(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/standard-write", nil)
	req.Header.Set("X-Aegis-Trust-Tier", string(authz.TrustTierLowTrustReview))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}

	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/standard-write", nil)
	reqOK.Header.Set("X-Aegis-Trust-Tier", string(authz.TrustTierStandard))
	respOK, err := app.Test(reqOK)
	if err != nil {
		t.Fatalf("app.Test ok: %v", err)
	}
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", respOK.StatusCode)
	}

	if got := QuarantineHTTPStatus(authz.ErrTrustTierMixConflict); got != http.StatusConflict {
		t.Fatalf("QuarantineHTTPStatus(mix) = %d, want 409", got)
	}
}
