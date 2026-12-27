package main

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func nodeStatusPayload(n cluster.NodeStatus) fiber.Map {
	status := "offline"
	if n.Online {
		if n.Active {
			status = "active"
		} else {
			status = "standby"
		}
	}
	return fiber.Map{
		"id":                n.NodeID,
		"status":            status,
		"region":            "local",
		"last_heartbeat_at": n.LastHeartbeat.UTC().Format(time.RFC3339Nano),
		"active_runs":       n.ActiveLoad,
		"labels":            n.Labels,
		"models":            n.Models,
		"default_model":     n.DefaultModel,
		"workspaces":        n.Workspaces,
		"online":            n.Online,
		"active":            n.Active,
	}
}

func appendNodeAudit(ctx context.Context, ledger audit.Ledger, c fiber.Ctx, action, nodeID string) {
	if ledger == nil {
		return
	}
	actorID := ""
	wsID := "ws_default"
	if p, ok := auth.PrincipalFrom(c); ok {
		actorID = p.ID
		if len(p.Workspaces) > 0 && strings.TrimSpace(p.Workspaces[0]) != "" {
			wsID = strings.TrimSpace(p.Workspaces[0])
		}
	}
	_, _ = ledger.Append(ctx, audit.Event{
		OccurredAt:  time.Now().UTC(),
		WorkspaceID: wsID,
		PrincipalID: actorID,
		Action:      action,
		Command:     nodeID,
		Outcome:     "ok",
	})
}

// registerNodeAdminRoutes mounts the live /api/v1/nodes admin endpoints backed
// by cluster.Registry (list, active/standby toggle, mark offline).
func registerNodeAdminRoutes(app *fiber.App, idp auth.IdentityProvider, reg *cluster.Registry, ledger audit.Ledger) {
	g := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	registerNodeAdminRoutesOnRouter(g, reg, ledger, nil)
}

// registerNodeAdminRoutesOnRouter mounts /nodes on an already-authenticated,
// audit-wrapped /api/v1 router (app.API) so every call passes through
// audit.RecordMiddlewareFor (R1/R3), and optionally publishes immediate NATS
// standby signals when an operator toggles node active state.
func registerNodeAdminRoutesOnRouter(api fiber.Router, reg *cluster.Registry, ledger audit.Ledger, onStandby func(nodeID string, active bool)) {
	g := api.Group("/nodes", authz.RequireAdminFlag)

	g.Get("/", func(c fiber.Ctx) error {
		online := reg.Online()
		sort.Slice(online, func(i, j int) bool { return online[i].NodeID < online[j].NodeID })
		items := make([]fiber.Map, 0, len(online))
		for _, n := range online {
			items = append(items, nodeStatusPayload(n))
		}
		return c.JSON(fiber.Map{"items": items})
	})

	g.Post("/:id/active", func(c fiber.Ctx) error {
		nodeID := strings.TrimSpace(c.Params("id"))
		if _, ok := reg.Get(nodeID); !ok {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "node not found", "code": "node.not_found"})
		}
		var body struct {
			Active *bool `json:"active"`
		}
		if err := c.Bind().Body(&body); err != nil || body.Active == nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "active boolean required"})
		}
		reg.SetActive(nodeID, *body.Active)
		if onStandby != nil {
			onStandby(nodeID, *body.Active)
		}
		action := "node.set_standby"
		if *body.Active {
			action = "node.set_active"
		}
		appendNodeAudit(c.Context(), ledger, c, action, nodeID)
		updated, _ := reg.Get(nodeID)
		return c.JSON(nodeStatusPayload(updated))
	})

	g.Post("/:id/offline", func(c fiber.Ctx) error {
		nodeID := strings.TrimSpace(c.Params("id"))
		if _, ok := reg.Get(nodeID); !ok {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "node not found", "code": "node.not_found"})
		}
		reg.SetOffline(nodeID, time.Now().UTC())
		appendNodeAudit(c.Context(), ledger, c, "node.set_offline", nodeID)
		updated, _ := reg.Get(nodeID)
		return c.JSON(nodeStatusPayload(updated))
	})
}
