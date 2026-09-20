// Package router - F13 automation routes (spec 2026-09-15). Mounted on its
// own /api/v1 group with the same bearer + audit middlewares (R1), so no
// RegisterRoutes signature change is needed.
package router

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

func randAutomationID(now time.Time) string {
	return fmt.Sprintf("aut_%d", now.UnixNano())
}

func randRunID() string {
	return fmt.Sprintf("run_%d_%04d", time.Now().UnixNano(), rand.Intn(10000))
}

// RegisterAutomationRoutes mounts:
//
//	POST  /api/v1/automations               create (interval trigger, v1)
//	GET   /api/v1/automations               list
//	PATCH /api/v1/automations/:id/enabled   toggle
//	POST  /api/v1/automations/:id/fire      fire once now (manual/console)
func RegisterAutomationRoutes(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger, store automation.AutomationStore, enq queue.Enqueuer, locker automation.OccurrenceLocker) {
	g := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))

	g.Post("/automations", func(c fiber.Ctx) error {
		var req struct {
			WorkspaceID     string `json:"workspace_id"`
			Prompt          string `json:"prompt"`
			Engine          string `json:"engine,omitempty"`
			Lane            string `json:"lane,omitempty"`
			IntervalSeconds int    `json:"interval_seconds"`
			PrincipalID     string `json:"principal_id,omitempty"`
		}
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if req.WorkspaceID == "" || req.Prompt == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "workspace_id and prompt required"})
		}
		if req.IntervalSeconds <= 0 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "interval_seconds must be positive (v1 trigger)"})
		}
		now := time.Now()
		a := automation.Automation{
			ID:          randAutomationID(now),
			WorkspaceID: req.WorkspaceID,
			Enabled:     true,
			Trigger:     automation.Trigger{Kind: automation.TriggerInterval, IntervalSeconds: req.IntervalSeconds},
			Template:    automation.TaskTemplate{WorkspaceID: req.WorkspaceID, PrincipalID: req.PrincipalID, Prompt: req.Prompt, Lane: req.Lane, Engine: req.Engine},
			CreatedAt:   now,
		}
		if err := store.Create(c.Context(), a); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: a.WorkspaceID, TaskID: "auto:" + a.ID,
				PrincipalID: a.Template.PrincipalID, Action: "automation.create", OccurredAt: now,
			})
		}
		return c.Status(fiber.StatusCreated).JSON(a)
	})

	g.Get("/automations", func(c fiber.Ctx) error {
		items, err := store.List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items})
	})

	g.Patch("/automations/:id/enabled", func(c fiber.Ctx) error {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if err := store.SetEnabled(c.Context(), c.Params("id"), req.Enabled); err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"ok": true})
	})

	g.Post("/automations/:id/fire", func(c fiber.Ctx) error {
		ctx := context.Background()
		if _, gerr := store.Get(c.Context(), c.Params("id")); gerr != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": gerr.Error()})
		}
		n, err := automation.FireOnce(ctx, store, enq, locker, c.Params("id"), randRunID, time.Now())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"fired": n})
	})
}
