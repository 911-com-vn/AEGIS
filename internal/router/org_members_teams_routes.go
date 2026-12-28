package router

import (
	"context"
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

// isWorkspaceOrgAdmin verifies that p is a human principal with either the
// platform admin flag or an active workspace owner/admin membership in ws.
// Fail-closed: non-admin workspace members cannot mutate memberships, teams,
// grants, invites, org chart, or join requests.
func isWorkspaceOrgAdmin(ctx context.Context, p auth.Principal, ws string, memberStore org.Store) bool {
	if p.Kind != auth.KindHuman || p.ID == "" {
		return false
	}
	if authz.HasAdminFlag(p) {
		return true
	}
	if memberStore == nil {
		return false
	}
	members, err := memberStore.ListMembers(ctx, ws)
	if err != nil {
		return false
	}
	for _, m := range members {
		if m.PrincipalID == p.ID && m.Status == org.StatusActive &&
			(m.Role == org.RoleOwner || m.Role == org.RoleAdmin) {
			return true
		}
	}
	return false
}

// RegisterOrgMembersAndTeamsRoutes mounts Wave Org-1 endpoints under /api/v1:
//   - GET/PUT/DELETE /workspaces/:ws/members
//   - GET/POST/PATCH/DELETE /workspaces/:ws/teams
//   - GET/POST/DELETE /workspaces/:ws/teams/:teamId/members
func RegisterOrgMembersAndTeamsRoutes(api fiber.Router, store org.Store, ledger audit.Ledger) {
	if api == nil || store == nil {
		return
	}

	requireWsAccess := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, "", false
		}
		ws := strings.TrimSpace(c.Params("ws"))
		if ws == "" || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(ws)) {
			// R17 stealth 404.
			_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
			return auth.Principal{}, "", false
		}
		return p, ws, true
	}

	requireHumanOrgAdmin := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ws, ok := requireWsAccess(c)
		if !ok {
			return auth.Principal{}, "", false
		}
		if p.Kind != auth.KindHuman {
			_ = c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_org"})
			return auth.Principal{}, "", false
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, store) {
			_ = c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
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

	// ---- Workspace Memberships ----
	api.Get("/workspaces/:ws/members", func(c fiber.Ctx) error {
		_, ws, ok := requireWsAccess(c)
		if !ok {
			return nil
		}
		items, err := store.ListMembers(c.Context(), ws)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "members": items})
	})

	api.Put("/workspaces/:ws/members/:principalId", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		var body struct {
			PrincipalKind string `json:"principal_kind"`
			Role          string `json:"role"`
			Status        string `json:"status"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		pid := strings.TrimSpace(c.Params("principalId"))
		saved, err := store.UpsertMember(c.Context(), org.WorkspaceMembership{
			WorkspaceID:   ws,
			PrincipalKind: strings.TrimSpace(body.PrincipalKind),
			PrincipalID:   pid,
			Role:          strings.TrimSpace(body.Role),
			Status:        strings.TrimSpace(body.Status),
			AddedBy:       p.ID,
		})
		if err != nil {
			switch {
			case errors.Is(err, org.ErrLastOwnerRequired):
				return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "last_owner_protected"})
			case errors.Is(err, org.ErrInvalidInput):
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			default:
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		emitAudit(c, ws, p.ID, "org.membership.upsert", pid+":"+saved.Role+":"+saved.Status)
		return c.JSON(fiber.Map{"member": saved})
	})

	api.Delete("/workspaces/:ws/members/:principalId", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		pid := strings.TrimSpace(c.Params("principalId"))
		if err := store.RemoveMember(c.Context(), ws, pid); err != nil {
			switch {
			case errors.Is(err, org.ErrLastOwnerRequired):
				return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "last_owner_protected"})
			case errors.Is(err, org.ErrNotFound):
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "member_not_found"})
			default:
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		emitAudit(c, ws, p.ID, "org.membership.remove", pid)
		return c.JSON(fiber.Map{"ok": true})
	})

	// ---- Teams / Departments ----
	api.Get("/workspaces/:ws/teams", func(c fiber.Ctx) error {
		_, ws, ok := requireWsAccess(c)
		if !ok {
			return nil
		}
		includeArchived := strings.EqualFold(c.Query("include_archived"), "true")
		items, err := store.ListTeams(c.Context(), ws, includeArchived)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "teams": items})
	})

	api.Post("/workspaces/:ws/teams", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		var body struct {
			Slug                      string `json:"slug"`
			Name                      string `json:"name"`
			Description               string `json:"description"`
			DeptID                    string `json:"dept_id"`
			DefaultResourceVisibility string `json:"default_resource_visibility"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		created, err := store.CreateTeam(c.Context(), org.Team{
			WorkspaceID:               ws,
			Slug:                      body.Slug,
			Name:                      body.Name,
			Description:               body.Description,
			DeptID:                    body.DeptID,
			DefaultResourceVisibility: body.DefaultResourceVisibility,
			CreatedBy:                 p.ID,
		})
		if err != nil {
			switch {
			case errors.Is(err, org.ErrDuplicateSlug):
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "team_slug_exists"})
			case errors.Is(err, org.ErrInvalidInput):
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			default:
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		emitAudit(c, ws, p.ID, "org.team.create", created.ID+":"+created.Slug)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"team": created})
	})

	api.Patch("/workspaces/:ws/teams/:teamId", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		var body struct {
			Name                      string `json:"name"`
			Description               string `json:"description"`
			DefaultResourceVisibility string `json:"default_resource_visibility"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		updated, err := store.UpdateTeam(c.Context(), ws, c.Params("teamId"), body.Name, body.Description, body.DefaultResourceVisibility)
		if err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "team_not_found"})
			}
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.team.update", updated.ID)
		return c.JSON(fiber.Map{"team": updated})
	})

	api.Delete("/workspaces/:ws/teams/:teamId", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		if err := store.ArchiveTeam(c.Context(), ws, c.Params("teamId")); err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "team_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.team.archive", c.Params("teamId"))
		return c.JSON(fiber.Map{"ok": true})
	})

	// ---- Team Members ----
	api.Get("/workspaces/:ws/teams/:teamId/members", func(c fiber.Ctx) error {
		_, ws, ok := requireWsAccess(c)
		if !ok {
			return nil
		}
		items, err := store.ListTeamMembers(c.Context(), ws, c.Params("teamId"))
		if err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "team_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"team_id": c.Params("teamId"), "members": items})
	})

	api.Post("/workspaces/:ws/teams/:teamId/members", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		var body struct {
			PrincipalKind string `json:"principal_kind"`
			PrincipalID   string `json:"principal_id"`
			Role          string `json:"role"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		saved, err := store.UpsertTeamMember(c.Context(), org.TeamMember{
			WorkspaceID:   ws,
			TeamID:        c.Params("teamId"),
			PrincipalKind: body.PrincipalKind,
			PrincipalID:   body.PrincipalID,
			Role:          body.Role,
			AddedBy:       p.ID,
		})
		if err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "team_not_found"})
			}
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.team.member.upsert", c.Params("teamId")+":"+saved.PrincipalID+":"+saved.Role)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"member": saved})
	})

	api.Delete("/workspaces/:ws/teams/:teamId/members/:principalId", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanOrgAdmin(c)
		if !ok {
			return nil
		}
		if err := store.RemoveTeamMember(c.Context(), ws, c.Params("teamId"), c.Params("principalId")); err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "team_member_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.team.member.remove", c.Params("teamId")+":"+c.Params("principalId"))
		return c.JSON(fiber.Map{"ok": true})
	})
}
