package audit

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

// auditWorkspaceID resolves the workspace for an audit event. Routes with
// named ws_id params keep working; routes that resolve workspace from the
// principal/body may set audit.workspace_id in Locals (F15 /factories).
func auditWorkspaceID(c fiber.Ctx) string {
	if v, ok := c.Locals("audit.workspace_id").(string); ok && v != "" {
		return v
	}
	return c.Params("ws_id")
}

// ChainFunc returns the principals behind id in a workspace, from the human who
// delegated down to id itself.
type ChainFunc func(ctx context.Context, id, workspaceID string) []string

// RecordMiddlewareFor returns a Fiber handler that records every
// authenticated request to the Ledger. The handler is suitable for
// registering as middleware on a Fiber group via app.Group(prefix, ...)
// BEFORE any route is registered, so the middleware covers every path
// mounted under that prefix (Fiber v3 ordering: a Use after a route
// does not apply to that route).
//
// MUST be installed AFTER auth.RequireBearerHandler so
// `auth.PrincipalFrom(c)` returns a non-zero principal.
//
// chain resolves the principal's authority chain (N5); nil records the
// principal alone.
func RecordMiddlewareFor(l Ledger, chain ChainFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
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
		tenantID := extractSuffix(p.ID, 0)
		if !strings.HasPrefix(tenantID, "tnt_") {
			tenantID = "tnt_" + tenantID
		}
		ev := Event{
			OccurredAt:  timeNow(),
			TenantID:    tenantID, // simplified; F3.5+ uses OIDC tenant claim
			WorkspaceID: auditWorkspaceID(c),
			PrincipalID: p.ID,
			AuthorityChain: []string{p.ID},
			Action:         c.Method() + " " + c.FullPath(),
			Outcome:        outcome,
		}
		if chain != nil {
			ev.AuthorityChain = chain(ctx, p.ID, ev.WorkspaceID)
		}
		// F12 D5 precondition: append synchronously so the error is
		// surfaced and the request context is still valid (fasthttp
		// reuses the ctx after the handler returns). Audit integrity
		// matters more than request latency; a failed append is logged
		// but does not fail the request (audit is best-effort).
		//
		// F12 D5: redact PII from the command before it enters the
		// append-only ledger, so the hash chain never stores raw PII.
		// The redacted form is what the chain hashes and stores, so
		// VerifyChain still passes.
		if ev.Command != "" {
			ev.Command, _ = redact.Redact(ev.Command)
		}
		if _, aerr := l.Append(ctx, ev); aerr != nil {
			log.Printf("audit: append failed: %v", aerr)
		}
		return err
	}
}

// RecordMiddleware is the legacy form kept for backward compatibility
// with prior callers (tests, scripts). New code should use
// RecordMiddlewareFor(l) and register the returned handler on a group
// BEFORE any route is registered.
func RecordMiddleware(router fiber.Router, l Ledger) {
	router.Use(RecordMiddlewareFor(l, nil))
}

// shims so the file compiles standalone
func timeNow() (t time.Time) { return timeNowReal() }

var timeNowReal = time.Now

var extractSuffix = func(s string, n int) string {
	// placeholder; real impl derives tenant from OIDC token
	return "tnt_unknown"
}
