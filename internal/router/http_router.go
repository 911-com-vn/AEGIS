// Package router wires HTTP endpoints for the Gateway.
package router

import (
	"context"
	"crypto/rand"
	"net/http"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/console"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
)

// RegisterRoutes attaches all headless API endpoints to the Fiber app.
//
// F2 wires only the routing structure + placeholder auth. Full request
// handling (validation, Asynq enqueue, response shapes) is in F2 task 12+.
//
// F5 augments the approval endpoint via the optional approvalDeps:
// when supplied, the F5 variant (RegisterApprovalRoutesWithDeps) replaces
// the F4 baseline so create-time notification + idempotency are wired.
func RegisterRoutes(app *fiber.App, hub *stream.Hub, sched queue.Enqueuer, idem *idempotency.InMemoryStore, idp auth.IdentityProvider, ledger audit.Ledger, allowlist []string, prov knowledge.Provider, approvalDeps *ApprovalDeps, tb budget.TaskBudget) {
	if prov == nil {
		prov = knowledge.Noop{}
	}
	// Anonymous: /healthz
	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })

	// Authenticated API.
	// P0-C1 fix (F0-F11 review): auth + audit middlewares MUST be attached
	// to the group BEFORE any route is registered. In Fiber v3, a
	// middleware attached via Router.Use after a concrete route does
	// not run for that route; passing the middlewares to app.Group()
	// ensures they cover every /api/v1 path.
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))

	// POST /api/v1/runs — dispatch a new run
	api.Post("/runs", func(c fiber.Ctx) error {
		var body struct {
			WorkspaceID    string         `json:"workspace_id"`
			PrincipalID    string         `json:"principal_id"`
			Prompt         string         `json:"prompt"`
			Profile        string         `json:"profile"`
			Context        map[string]any `json:"context,omitempty"`
			IdempotencyKey string         `json:"idempotency_key,omitempty"`
			NodeID         string         `json:"node_id,omitempty"`
			CallbackURL    string         `json:"callback_url,omitempty"`
			// BudgetUSD is the task's spend ceiling in dollars. Optional; zero
			// means "no ceiling recorded", which is not the same as "unlimited"
			// enforcement - unbudgeted tasks simply cannot be charged.
			BudgetUSD float64 `json:"budget_usd,omitempty"`
			Engine    string  `json:"engine,omitempty"` // coding agent: claude|codex|agy
			SessionID string  `json:"session_id,omitempty"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).SendString(`{"error":"invalid body"}`)
		}
		// Lane classifier (Task 2)
		lane := ClassifyLane(body.Prompt, LoadLaneKeywords())
		// Generate run_id (ULID)
		runID := "run_" + newULID()
		// Idempotency: ONE atomic check-and-reserve.
		//
		// A separate Get + Put is a TOCTOU race: every concurrent caller with the
		// same key missed the Get, minted its own run_id, and dispatched — one key
		// produced up to 11 runs in internal/router/idempotency_race_test.go.
		// Reserve fuses the check and the write, and its winner/loser verdict is
		// honoured here instead of being discarded.
		if body.IdempotencyKey != "" && idem != nil {
			if existing, created := idem.Reserve(body.WorkspaceID, body.IdempotencyKey, runID); !created {
				return c.Status(fiber.StatusOK).JSON(fiber.Map{
					"run_id":            existing,
					"status":            "QUEUED",
					"delivery":          "webhook",
					"idempotent_replay": true,
				})
			}
		}
		// Enqueue (Task 3)
		ctxMap := cloneContext(body.Context)
		dl := 150 * time.Millisecond
		if lane == LaneSlow {
			dl = 400 * time.Millisecond
		}
		// F12 D6: relevance precheck — skip Step-0 grounding retrieval for
		// short prompts or workspaces without knowledge, saving tokens/cost
		// (Budget, N3). wsHasKnowledge defaults to true until the F12.1+
		// per-workspace cache lands.
		if knowledge.NeedsGrounding(body.Prompt, string(lane), true) {
			snippets, _ := prov.Retrieve(c.Context(), knowledge.RetrieveQuery{
				WorkspaceID: body.WorkspaceID,
				Query:       body.Prompt,
				Deadline:    dl,
			})
			// F12 D2: when a codegraph provider is configured, resolve
			// precise source references and append a "Sources:" section
			// to the grounding block. Nil provider degrades to the
			// existing JoinGrounding (N3 fail-open for auxiliary).
			var g string
			if approvalDeps != nil && approvalDeps.Codegraph != nil {
				refs, _ := approvalDeps.Codegraph.Resolve(c.Context(), knowledge.RetrieveQuery{
					WorkspaceID: body.WorkspaceID,
					Query:       body.Prompt,
				})
				g = knowledge.JoinGroundingWithSources(snippets, refs)
			} else {
				g = knowledge.JoinGrounding(snippets)
			}
			if g != "" {
				if ctxMap == nil {
					ctxMap = map[string]any{}
				}
				ctxMap["grounding"] = g
			} else {
				delete(ctxMap, "grounding")
			}
		} else {
			delete(ctxMap, "grounding")
		}
		taskID := "tsk_" + newULID()
		// Record the ceiling BEFORE the run is enqueued, so the very first
		// run.finished event already has a limit to charge against. Setting it
		// after enqueue would let a fast run finish uncharged.
		if tb != nil && body.BudgetUSD > 0 {
			tb.SetLimit(taskID, budget.TenthsFromUSD(body.BudgetUSD))
		}
		task := queue.DispatchTask{
			WorkspaceID: body.WorkspaceID,
			PrincipalID: body.PrincipalID,
			TaskID:      taskID,
			// Tenant placeholder; F3.5 replaces with the real OIDC tenant claim.
			TenantID:  "tnt_default",
			RunID:     runID,
			Lane:      string(lane),
			Prompt:    body.Prompt,
			Engine:    body.Engine,
			SessionID: body.SessionID,
			Context:   ctxMap,
		}
		if sched == nil {
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"scheduler not configured"}`)
		}
		if _, err := sched.Enqueue(c.Context(), task); err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString(`{"error":"enqueue failed"}`)
		}
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
			"run_id":   runID,
			"task_id":  taskID,
			"status":   "QUEUED",
			"delivery": "webhook",
			"lane":     string(lane),
		})
	})

	// GET /api/v1/runs/:id — run state (run completion: reads the
	// RunStore populated by the NATS consumer on run events).
	api.Get("/runs/:id", func(c fiber.Ctx) error {
		status := "UNKNOWN"
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			if s, ok := approvalDeps.RunStore.Get(c.Params("id")); ok {
				status = s
			}
		}
		return c.JSON(fiber.Map{"run_id": c.Params("id"), "status": status})
	})

	// POST /api/v1/runs/:id/await — block until done
	api.Post("/runs/:id/await", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"await not yet implemented"}`)
	})

	// POST /api/v1/runs/:id/interrupt — SIGINT
	api.Post("/runs/:id/interrupt", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"interrupt not yet implemented"}`)
	})

	// GET /api/v1/runs/:id/events — SSE stream
	api.Get("/runs/:id/events", func(c fiber.Ctx) error {
		runID := c.Params("id")
		lastEventID := c.Get("Last-Event-ID")
		h := stream.NewHandler(hub)
		// Bridge fiber.Ctx to net/http via adaptor.HTTPHandler so we can
		// delegate to the existing stream.Handler.ServeSSE (net/http).
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = h.ServeSSE(w, r, runID, lastEventID)
		}))(c)
	})

	// GET /api/v1/tasks/:id — run tree + budget spent
	api.Get("/tasks/:id", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"tasks not yet implemented"}`)
	})

	// POST /api/v1/tasks/:id/cancel — cancel run tree
	api.Post("/tasks/:id/cancel", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"cancel not yet implemented"}`)
	})

	// F5: when approval deps are supplied, mount the F5 approval variant
	// (idempotency + notify on create) instead of the F4 baseline.
	if approvalDeps != nil && approvalDeps.Store != nil {
		RegisterApprovalRoutesWithDeps(api, approvalDeps.Store, approvalDeps.Idem, approvalDeps.Notifier, approvalDeps.Routing, ledger)
	}

	// F5: webhook receiver (POST /api/v1/webhooks/approvals) for external
	// deciders — HMAC verify + Idempotency-Key cache + dispatch to the
	// approval state machine. Nil-tolerant.
	if approvalDeps != nil && approvalDeps.WebhookVerifier != nil {
		approval.RegisterWebhookReceiver(app, approvalDeps.WebhookVerifier, approvalDeps.Idem, ledger, approvalDeps.WebhookDispatch)
	}

	// F5b: Admin Console SPA. The P0-C2 fix changed the auth gate
	// to require a verified principal (HMAC + agent.admin.console
	// claim). The P2-F5b fix splits the gate so the SPA entry point
	// (/admin/) is reachable by browsers (which send no Authorization
	// on initial navigation); only /admin/api/* (the data plane) is
	// gated. Internal-admin deployment must keep /admin behind a VPN
	// or SSO gateway per the existing F4 design D3.
	apiV1 := app.Group("/admin/api", authz.RequireAdminFlag)
	apiV1.Get("/runs", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Get("/principals", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Post("/principals/:id/suspend", func(c fiber.Ctx) error { return c.Status(fiber.StatusNoContent).SendString("") })
	apiV1.Get("/workspaces", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Get("/nodes", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Get("/audit", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	console.Mount(app, "/admin")
}

// ApprovalDeps carries the F5 approval dependencies for the RegisterRoutes
// call. When fully configured (at minimum Store is non-nil), the F5 variant
// of the approval endpoints replaces the F4 baseline so that create-time
// notifications + idempotency are wired.
type ApprovalDeps struct {
	Store    ApprovalStore
	Idem     approval.IdempotencyStore
	Notifier approval.Notifier
	Routing  *approval.RoutingConfig

	// Webhook receiver: when configured, also mounts
	// POST /api/v1/webhooks/approvals. Verifier required; Dispatch/Idem
	// optional.
	WebhookVerifier *approval.WebhookVerifier
	WebhookDispatch func(ctx context.Context, body []byte) error

	// Codegraph (F12 D2): optional codebase-graph provider. When set, the
	// Step-0 grounding block appends a "Sources:" section with precise
	// file references. Nil degrades to the existing JoinGrounding (N3).
	Codegraph knowledge.CodegraphProvider

	// RunStore (run completion): optional per-run status store read by
	// GET /runs/:id. Nil degrades the endpoint to the UNKNOWN stub.
	RunStore *cluster.RunStateStore
}

func cloneContext(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// newULID returns a fresh 26-char Crockford base32 ULID.
func newULID() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	out := make([]byte, 26)
	ts := time.Now().UnixMilli()
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[ts&0x1f]
		ts >>= 5
	}
	for i := 10; i < 26; i++ {
		var b [1]byte
		_, _ = rand.Read(b[:])
		out[i] = alphabet[int(b[0])&0x1f]
	}
	return string(out)
}
