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
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		ev := Event{
			OccurredAt:     timeNow(),
			TenantID:       "tnt_" + extractSuffix(p.ID, 0), // simplified; F3.5+ uses OIDC tenant claim
			WorkspaceID:    c.Params("ws_id"),
			PrincipalID:    p.ID,
			AuthorityChain: p.Groups, // simplified; real impl threads full chain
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
