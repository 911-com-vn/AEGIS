package router

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/org"
	"github.com/gofiber/fiber/v3"
)

// RegisterOrgGrantsRoutes mounts Wave Org-2 endpoints under /api/v1:
//   - GET /permission-catalog
//   - GET/PUT/DELETE /workspaces/:ws/principals/:id/grants
//   - GET/PATCH /workspaces/:ws/agents/:id/interaction-permissions
func RegisterOrgGrantsRoutes(api fiber.Router, store org.GrantsStore, memberStore org.Store, ledger audit.Ledger) {
	if api == nil || store == nil {
		return
	}

	requireWs := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, "", false
		}
		ws := strings.TrimSpace(c.Params("ws"))
		if ws == "" || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(ws)) {
			_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
			return auth.Principal{}, "", false
		}
		return p, ws, true
	}

	emitAudit := func(c fiber.Ctx, ws, actorID, action, cmd string) {
		if ledger == nil {
			return
		}
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt:  time.Now().UTC(),
			WorkspaceID: ws,
			PrincipalID: actorID,
			Action:      action,
			Command:     cmd,
			Outcome:     "ok",
		})
	}

	api.Get("/permission-catalog", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"permissions":      authz.PermissionCatalog,
			"interaction_keys": authz.InteractionPermissionKeys,
		})
	})

	api.Get("/workspaces/:ws/principals/:id/grants", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := store.ListGrants(c.Context(), ws, c.Params("id"))
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "principal_id": c.Params("id"), "grants": items})
	})

	api.Put("/workspaces/:ws/principals/:id/grants", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_grants"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		var body struct {
			PrincipalKind string         `json:"principal_kind"`
			PermissionKey string         `json:"permission_key"`
			Scope         map[string]any `json:"scope"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		saved, err := store.UpsertGrant(c.Context(), org.PermissionGrant{
			WorkspaceID:   ws,
			PrincipalKind: body.PrincipalKind,
			PrincipalID:   c.Params("id"),
			PermissionKey: body.PermissionKey,
			Scope:         body.Scope,
			GrantedBy:     p.ID,
		})
		if err != nil {
			if errors.Is(err, org.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.grant.upsert", saved.PrincipalID+":"+saved.PermissionKey)
		return c.JSON(fiber.Map{"grant": saved})
	})

	api.Delete("/workspaces/:ws/principals/:id/grants/:permKey", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_grants"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		if err := store.RevokeGrant(c.Context(), ws, c.Params("id"), c.Params("permKey")); err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "grant_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.grant.revoke", c.Params("id")+":"+c.Params("permKey"))
		return c.JSON(fiber.Map{"ok": true})
	})

	api.Get("/workspaces/:ws/agents/:id/interaction-permissions", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		pol, err := store.GetInteractionPolicy(c.Context(), ws, c.Params("id"))
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"policy": pol})
	})

	api.Patch("/workspaces/:ws/agents/:id/interaction-permissions", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_interaction_policy"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		var body struct {
			Overrides map[string]*bool `json:"overrides"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		pol, err := store.PatchInteractionPolicy(c.Context(), ws, c.Params("id"), body.Overrides, p.ID)
		if err != nil {
			if errors.Is(err, org.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.agent_interaction.patch", c.Params("id"))
		return c.JSON(fiber.Map{"policy": pol})
	})
}
