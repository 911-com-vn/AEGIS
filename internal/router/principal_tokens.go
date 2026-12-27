package router

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/capability"
	"github.com/go-jose/go-jose/v3"
	"github.com/gofiber/fiber/v3"
)

var (
	tokenIssuerOnce sync.Once
	tokenIssuerInst *capability.JWTIssuer
	tokenIssuerErr  error
)

func getTokenIssuer() (*capability.JWTIssuer, error) {
	tokenIssuerOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			tokenIssuerErr = err
			return
		}
		signer, err := jose.NewSigner(
			jose.SigningKey{Algorithm: jose.RS256, Key: key},
			(&jose.SignerOptions{}).WithType("JWT"),
		)
		if err != nil {
			tokenIssuerErr = err
			return
		}
		tokenIssuerInst = capability.NewJWTIssuer(signer, &key.PublicKey, "aegis-gateway", "aegis-capability")
	})
	return tokenIssuerInst, tokenIssuerErr
}

// SetCapabilityJWTIssuer allows tests or gateway startup to inject a persistent
// RS256 issuer instead of the lazily generated process keypair.
func SetCapabilityJWTIssuer(issuer *capability.JWTIssuer) {
	tokenIssuerOnce.Do(func() {})
	tokenIssuerInst = issuer
	tokenIssuerErr = nil
}

// VerifyCapabilityToken verifies a signed capability JWT (such as
// X-Aegis-Capability on F20 artifact uploads) against the active issuer.
func VerifyCapabilityToken(ctx context.Context, raw string) (capability.Claims, error) {
	issuer, err := getTokenIssuer()
	if err != nil || issuer == nil {
		return capability.Claims{}, fmt.Errorf("capability issuer unavailable: %w", err)
	}
	return issuer.Verify(ctx, raw)
}

func newTokenID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return "cap_" + hex.EncodeToString(buf[:])
}

func hasApproveScope(scopes []string) bool {
	for _, sc := range scopes {
		s := strings.ToLower(strings.TrimSpace(sc))
		if strings.Contains(s, "approve") || strings.Contains(s, "delegate") || strings.Contains(s, "suspend") {
			return true
		}
	}
	return false
}

func registerPrincipalTokenRoutes(api fiber.Router, ledger audit.Ledger) {
	// List issued capability token metadata (raw JWT is never returned here).
	api.Get("/principals/:id/tokens", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		id := c.Params("id")
		store := getAdminTokenStore()
		items, err := store.ListBySubject(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "storage": adminTokenStorageKind()})
	})

	// Issue / delegate a short-lived capability token (human-only per S9/§4.2).
	api.Post("/principals/:id/delegate", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		actor, ok := auth.PrincipalFrom(c)
		if !ok || actor.ID == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if actor.Kind == auth.KindAgent {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "agent principals cannot delegate via REST endpoint (N4/S7)",
				"code":  "delegation.agent_forbidden",
			})
		}

		subjectID := strings.TrimSpace(c.Params("id"))
		subjectKind := "agent"
		if strings.HasPrefix(subjectID, "usr_") {
			subjectKind = "human"
		}

		var body struct {
			WorkspaceID   string               `json:"workspace_id"`
			Scope         []string             `json:"scope"`
			RiskClass     capability.RiskClass `json:"risk_class"`
			TTLSeconds    int                  `json:"ttl_seconds"`
			MaxDepth      int                  `json:"max_depth"`
			ParentTokenID string               `json:"parent_token_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		body.WorkspaceID = strings.TrimSpace(body.WorkspaceID)
		if body.WorkspaceID == "" {
			body.WorkspaceID = "ws_default"
		}
		if body.RiskClass == "" {
			body.RiskClass = capability.RiskWriteLocal
		}
		if !body.RiskClass.Valid() {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid risk_class"})
		}
		if subjectKind == "agent" && hasApproveScope(body.Scope) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "S7/S9: agent capability tokens cannot include approve/delegate/suspend scopes",
				"code":  "delegation.forbidden_scope",
			})
		}
		ttl := time.Duration(body.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 2 * time.Hour
		}
		if ttl > 24*time.Hour {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": "ttl_seconds must not exceed 86400 (24h)",
				"code":  "delegation.ttl_exceeded",
			})
		}
		maxDepth := body.MaxDepth
		if maxDepth <= 0 {
			maxDepth = 3
		}
		if maxDepth > 3 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": "max_depth cannot exceed 3",
				"code":  "delegation.depth_exceeded",
			})
		}

		now := time.Now().UTC()
		claims := capability.Claims{
			Subject:        subjectID,
			Workspace:      body.WorkspaceID,
			Scope:          capability.Scope(body.Scope),
			RiskClass:      body.RiskClass,
			Depth:          0,
			MaxDepth:       maxDepth,
			ParentTokenID:  strings.TrimSpace(body.ParentTokenID),
			AuthorityChain: []string{actor.ID, subjectID},
			IssuedAt:       now,
			ExpiresAt:      now.Add(ttl),
		}

		tokenStore := getAdminTokenStore()
		if claims.ParentTokenID != "" {
			parent, err := tokenStore.Get(c.Context(), claims.ParentTokenID)
			if err != nil {
				return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "parent token not found", "code": "delegation.parent_not_found"})
			}
			if parent.Revoked {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "parent token is revoked", "code": "delegation.parent_revoked"})
			}
			if !parent.ExpiresAt.After(now) {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "parent token has expired", "code": "delegation.parent_expired"})
			}
			parentClaims := capability.Claims{
				Subject:        parent.SubjectID,
				Workspace:      parent.WorkspaceID,
				Scope:          capability.Scope(parent.Scope),
				RiskClass:      parent.RiskClass,
				Depth:          parent.Depth,
				MaxDepth:       parent.MaxDepth,
				AuthorityChain: parent.AuthorityChain,
				ExpiresAt:      parent.ExpiresAt,
			}
			if claims.ExpiresAt.After(parent.ExpiresAt) {
				claims.ExpiresAt = parent.ExpiresAt
			}
			claims.Depth = parent.Depth + 1
			if claims.MaxDepth > parent.MaxDepth {
				claims.MaxDepth = parent.MaxDepth
			}
			claims.AuthorityChain = append(append([]string{}, parent.AuthorityChain...), subjectID)
			if err := capability.Attenuate(&parentClaims, &claims); err != nil {
				return c.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{"error": err.Error(), "code": "delegation.attenuation_failed"})
			}
		}

		if err := claims.Validate(); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "delegation.invalid_claims"})
		}

		issuer, err := getTokenIssuer()
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": fmt.Sprintf("token issuer: %v", err)})
		}
		signed, err := issuer.Issue(c.Context(), claims)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}

		rec := capability.TokenRecord{
			TokenID:        newTokenID(),
			IssuerID:       actor.ID,
			IssuerKind:     string(actor.Kind),
			WorkspaceID:    claims.Workspace,
			SubjectID:      claims.Subject,
			SubjectKind:    subjectKind,
			Scope:          []string(claims.Scope),
			RiskClass:      claims.RiskClass,
			Depth:          claims.Depth,
			MaxDepth:       claims.MaxDepth,
			ParentTokenID:  claims.ParentTokenID,
			AuthorityChain: claims.AuthorityChain,
			ExpiresAt:      claims.ExpiresAt,
			Revoked:        false,
			CreatedAt:      now,
		}
		if rec.IssuerKind == "" {
			rec.IssuerKind = "human"
		}
		if err := tokenStore.Create(c.Context(), rec); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  now,
				WorkspaceID: rec.WorkspaceID,
				PrincipalID: actor.ID,
				AuthorityChain: rec.AuthorityChain,
				Action:      "capability.issue",
				Outcome:     "ok",
			})
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{
			"record": rec,
			"token":  signed, // Returned exactly once; never persisted raw.
		})
	})

	// Revoke an issued capability token.
	api.Delete("/principals/:id/tokens/:tokenId", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		actor, _ := auth.PrincipalFrom(c)
		tokenID := c.Params("tokenId")
		store := getAdminTokenStore()
		rec, err := store.Revoke(c.Context(), tokenID)
		if errors.Is(err, capability.ErrTokenNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "token not found"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: rec.WorkspaceID,
				PrincipalID: actor.ID,
				Action:      "capability.revoke",
				Outcome:     "ok",
			})
		}
		return c.JSON(rec)
	})
}
