// Package router - F13 automation routes (spec 2026-09-15). Mounted on its
// own /api/v1 group with the same bearer + audit middlewares (R1), so no
// RegisterRoutes signature change is needed.
package router

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/integration"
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
func RegisterAutomationRoutes(g fiber.Router, ledger audit.Ledger, store automation.AutomationStore, enq queue.Enqueuer, locker automation.OccurrenceLocker) {
	if g == nil {
		return
	}
	limiter := integration.NewFireLimiterFromEnv()

	g.Post("/automations", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if len(p.Workspaces) == 0 {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "workspace_required"})
		}
		// F19-F2: workspace_id and principal_id are strictly derived from the
		// verified bearer principal; any caller-supplied body values are ignored.
		var req struct {
			Prompt          string   `json:"prompt"`
			Engine          string   `json:"engine,omitempty"`
			Lane            string   `json:"lane,omitempty"`
			TriggerKind     string   `json:"trigger_kind,omitempty"`
			IntervalSeconds int      `json:"interval_seconds"`
			TableSlug       string   `json:"table_slug,omitempty"`
			Ops             []string `json:"ops,omitempty"`
		}
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if req.Prompt == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "prompt required"})
		}
		kind := automation.TriggerInterval
		if req.TriggerKind != "" {
			kind = automation.TriggerKind(req.TriggerKind)
		}
		var trig automation.Trigger
		switch kind {
		case automation.TriggerInterval:
			if req.IntervalSeconds <= 0 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "interval_seconds must be positive (v1 trigger)"})
			}
			minInterval := automation.MinIntervalSecondsFromEnv()
			if req.IntervalSeconds < minInterval {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
					"error":               "interval_below_minimum",
					"min_interval_seconds": minInterval,
				})
			}
			trig = automation.Trigger{Kind: automation.TriggerInterval, IntervalSeconds: req.IntervalSeconds}
		case automation.TriggerDBChange:
			if req.TableSlug == "" {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "table_slug required for db_change trigger"})
			}
			ops := req.Ops
			if len(ops) == 0 {
				ops = []string{"insert", "update"}
			}
			trig = automation.Trigger{Kind: automation.TriggerDBChange, TableSlug: req.TableSlug, Ops: ops}
		default:
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "unsupported trigger_kind"})
		}
		ws := p.Workspaces[0]
		c.Locals("audit.workspace_id", ws)
		now := time.Now()
		a := automation.Automation{
			ID:          randAutomationID(now),
			WorkspaceID: ws,
			Enabled:     true,
			Trigger:     trig,
			Template:    automation.TaskTemplate{WorkspaceID: ws, PrincipalID: p.ID, Prompt: req.Prompt, Lane: req.Lane, Engine: req.Engine},
			CreatedAt:   now,
		}
		if err := store.Create(c.Context(), a); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: a.WorkspaceID, TaskID: "auto:" + a.ID,
				PrincipalID: p.ID, Action: "automation.create", Outcome: "ok", OccurredAt: now,
			})
		}
		return c.Status(fiber.StatusCreated).JSON(a)
	})

	g.Get("/automations", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		items, err := store.List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		scoped := make([]automation.Automation, 0, len(items))
		for _, a := range items {
			if p.HasWorkspaceAccess(a.WorkspaceID) {
				scoped = append(scoped, a)
			}
		}
		if c.Query("view") == "compact" {
			projected := make([]automation.AutomationProjection, 0, len(scoped))
			for _, a := range scoped {
				projected = append(projected, automation.ProjectAutomation(automation.FactoryAutomation{
					ID: a.ID, WorkspaceID: a.WorkspaceID, Enabled: a.Enabled, Name: a.Template.Prompt, LastStatus: a.LastRunID,
				}))
			}
			return c.JSON(fiber.Map{"items": projected})
		}
		return c.JSON(fiber.Map{"items": scoped})
	})

	g.Patch("/automations/:id/enabled", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if req.Enabled == nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "enabled is required"})
		}
		a, err := store.Get(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(a.WorkspaceID) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "automation_not_found"})
		}
		c.Locals("audit.workspace_id", a.WorkspaceID)
		if err := store.SetEnabled(c.Context(), a.ID, *req.Enabled); err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "automation_not_found"})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: a.WorkspaceID, TaskID: "auto:" + a.ID,
				PrincipalID: p.ID, Action: "automation.toggle", Outcome: "ok", OccurredAt: time.Now(),
			})
		}
		return c.JSON(fiber.Map{"ok": true})
	})

	g.Post("/automations/:id/fire", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if !f20IsAdmin(p) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "automations.admin_required"})
		}
		a, gerr := store.Get(c.Context(), c.Params("id"))
		if gerr != nil || !p.HasWorkspaceAccess(a.WorkspaceID) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "automation_not_found"})
		}
		c.Locals("audit.workspace_id", a.WorkspaceID)
		if a.Trigger.Kind != automation.TriggerInterval {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "automation_not_found"})
		}
		if err := limiter.Allow(a.WorkspaceID, a.ID); err != nil {
			if ledger != nil {
				_, _ = ledger.Append(c.Context(), audit.Event{
					WorkspaceID: a.WorkspaceID, TaskID: "auto:" + a.ID,
					PrincipalID: p.ID, Action: "automation.fire", Outcome: "throttled", OccurredAt: time.Now(),
				})
			}
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": err.Error()})
		}
		n, err := automation.FireOnce(c.Context(), store, enq, locker, a.ID, randRunID, time.Now())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil && n > 0 {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: a.WorkspaceID, TaskID: "auto:" + a.ID,
				PrincipalID: p.ID, Action: "automation.fire", Outcome: "ok", OccurredAt: time.Now(),
			})
		}
		return c.JSON(fiber.Map{"fired": n})
	})
}
