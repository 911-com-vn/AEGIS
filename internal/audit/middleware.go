package audit

import (
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// RecordMiddleware is Fiber middleware that records every authenticated
// request to the Ledger. MUST be installed after the auth middleware so
// `auth.PrincipalFrom(c)` returns a non-zero principal.
func RecordMiddleware(router fiber.Router, l Ledger) {
	router.Use(func(c fiber.Ctx) error {
		err := c.Next() // run downstream first so c.Route() resolves to the matched route
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return err // anonymous endpoint (e.g. /healthz) — skip
		}
		// Capture the request context synchronously: Fiber reuses the
		// underlying fasthttp.RequestCtx after the handler returns, so
		// reading c.Context() from a goroutine races with that release.
		ctx := c.Context()
		// outcome must satisfy the audit_ledger outcome CHECK constraint:
		//   outcome IN ('ok','denied','failed','safe_abort')
		// The previous value "error" violates the constraint and triggers
		//   ERROR: new row for relation "audit_ledger" violates check constraint
		// "audit_ledger_outcome_check"
		// on every failing authenticated request. Map handler errors to "failed";
		// "denied" is set by the auth middleware on its own (separate path) before
		// it short-circuits.
		outcome := "ok"
		if err != nil {
			outcome = "failed"
		}
		ev := Event{
			OccurredAt:     timeNow(),
			TenantID:       "tnt_" + extractSuffix(p.ID, 0), // simplified; F3.5+ uses OIDC tenant claim
			WorkspaceID:    c.Params("ws_id"),
			PrincipalID:    p.ID,
			// TODO(F6): replace with full N5 authority chain tracking from
			// internal/identity/authority_chain.go. Recording OIDC Groups here
			// would conflate RBAC groups with the human→agent provenance chain.
			AuthorityChain: []string{p.ID},
			Action:         c.Method() + " " + c.FullPath(),
			Outcome:        outcome,
		}
		// Best-effort async append; do not block request path.
		go func(ev Event) {
			_, _ = l.Append(ctx, ev)
		}(ev)
		return err
	})
}

// shims so the file compiles standalone
func timeNow() (t time.Time) { return timeNowReal() }

var timeNowReal = time.Now

var extractSuffix = func(s string, n int) string {
	// placeholder; real impl derives tenant from OIDC token
	return "tnt_unknown"
}
