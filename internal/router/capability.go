package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

// MintCapabilityRequest is the JSON body of POST /api/v1/capabilities.
// Per F4 design D1 + D2, the gateway mints a capability token signed
// with its own RS256 key. The token id is generated locally; the raw
// JWT is returned for the caller to forward to downstream services.
type MintCapabilityRequest struct {
	Subject        string               `json:"subject"`
	Workspace      string               `json:"workspace_id"`
	Scope          capability.Scope     `json:"scope"`
	RiskClass      capability.RiskClass `json:"risk_class"`
	TTLSeconds     int                  `json:"ttl_seconds"`
	MaxDepth       int                  `json:"max_depth,omitempty"`
	ParentTokenID  string               `json:"parent_token_id,omitempty"`
	AuthorityChain []string             `json:"authority_chain,omitempty"`
	// F20-F5: pinned artifact scope (workspace/factory/work_item/run).
	FactoryID  string `json:"factory_id,omitempty"`
	WorkItemID string `json:"work_item_id,omitempty"`
	StageRunID string `json:"stage_run_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}

// CapabilityIssuer is the contract RegisterCapabilityRoutes needs from
// the token issuer. Defined locally so this package does not depend on
// a package-level interface that may not exist yet (F4 issuer interface
// was planned but not promoted to a public name); *capability.JWTIssuer
// satisfies it.
type CapabilityIssuer interface {
	Issue(ctx context.Context, claims capability.Claims) (string, error)
}

// RegisterCapabilityRoutes attaches POST /api/v1/capabilities to api.
//
// The handler:
//   - validates the JSON body (subject + ttl required; default ttl 30m);
//   - applies F4 D0/D2 depth rules (depth ≤ max_depth; max_depth ≥ 0);
//   - derives AuthorityChain from the caller principal when not supplied;
//   - delegates signing to the CapabilityIssuer;
//   - records a capability.issue row in the audit ledger.
//
// ledger may be nil — audit is best-effort and never blocks the response.
func RegisterCapabilityRoutes(api fiber.Router, issuer CapabilityIssuer, ledger audit.Ledger) {
	api.Post("/capabilities", func(c fiber.Ctx) error {
		var req MintCapabilityRequest
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if req.Subject == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "subject required"})
		}
		if req.TTLSeconds <= 0 {
			req.TTLSeconds = 1800
		}
		if req.MaxDepth == 0 {
			req.MaxDepth = 3 // F4 design D4 default
		}
		if req.MaxDepth < 0 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "max_depth must be non-negative"})
		}

		principal := principalFromCtx(c)

		now := time.Now()
		chain := req.AuthorityChain
		if len(chain) == 0 {
			if principal.ID != "" {
				chain = []string{principal.ID}
			} else {
				chain = []string{req.Subject}
			}
		}

		claims := capability.Claims{
			Subject:        req.Subject,
			Workspace:      req.Workspace,
			Scope:          req.Scope,
			RiskClass:      req.RiskClass,
			IssuedAt:       now,
			ExpiresAt:      now.Add(time.Duration(req.TTLSeconds) * time.Second),
			Depth:          0,
			MaxDepth:       req.MaxDepth,
			ParentTokenID:  req.ParentTokenID,
			AuthorityChain: chain,
			FactoryID:      req.FactoryID,
			WorkItemID:     req.WorkItemID,
			StageRunID:     req.StageRunID,
			RunID:          req.RunID,
		}
		if !claims.RiskClass.Valid() {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid risk_class"})
		}

		// P2-F4 fix: Claims.Validate runs inside Issue (the issuer
		// now enforces ID format, workspace format, risk class domain,
		// depth range, and expires > issued). Surface the error as 400.
		// Derived-token attenuation (depth+1, scope subset, budget
		// equality, max_depth non-increase) is wired but not yet
		// enforced because the gateway has no token store to look up
		// the parent claims — F5.1+ will add the Postgres-backed token
		// store and the lookup path; until then we accept the parent
		// token ID as advisory input (the F6 attenuation library is
		// unit-tested and ready when the store is).
		raw, err := issuer.Issue(c.Context(), claims)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		tokenID := newCapabilityTokenID()

		if ledger != nil {
			_, _ = ledger.Append(c.Context(), auditEvent(principal, "capability.issue", tokenID, req))
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{
			"token_id": tokenID,
			"token":    raw,
		})
	})
}

// principalFromCtx returns the verified F3 principal stored by
// auth.RequireBearer, or an empty Principal for anonymous endpoints.
func principalFromCtx(c fiber.Ctx) auth.Principal {
	if p, ok := auth.PrincipalFrom(c); ok {
		return p
	}
	return auth.Principal{}
}

// auditEvent builds the ledger row for a capability.issue action.
// The token id is stashed in the Command field so it is searchable in
// the audit trail without adding a new column.
func auditEvent(p auth.Principal, action, tokenID string, req MintCapabilityRequest) audit.Event {
	return audit.Event{
		OccurredAt:     time.Now(),
		TenantID:       "tnt_unknown",
		WorkspaceID:    req.Workspace,
		PrincipalID:    p.ID,
		AuthorityChain: req.AuthorityChain,
		Action:         action,
		Command:        tokenID,
		Outcome:        "ok",
	}
}

// newCapabilityTokenID generates a fresh "cap_" prefixed token id.
// 16 bytes (128 bits) of entropy encoded as 32 hex chars.
func newCapabilityTokenID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "cap_" + hex.EncodeToString(b)
}
