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

// RegisterOrgHierarchyAndInviteRoutes mounts Wave Org-3 endpoints under /api/v1:
//   - GET /workspaces/:ws/org-chart
//   - PUT /workspaces/:ws/org-chart/reports-to
//   - DELETE /workspaces/:ws/org-chart/reports-to/:subordinateId
//   - GET/POST /workspaces/:ws/invites
//   - POST /workspaces/:ws/invites/:id/revoke
//   - POST /invites/:token/accept
//   - GET /workspaces/:ws/join-requests
//   - POST /workspaces/:ws/join-requests/:id/approve
//   - POST /workspaces/:ws/join-requests/:id/reject
func RegisterOrgHierarchyAndInviteRoutes(
	api fiber.Router,
	hStore org.HierarchyInviteStore,
	memberStore org.Store,
	ledger audit.Ledger,
) {
	if api == nil || hStore == nil {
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

	// ---- Org Chart ----
	api.Get("/workspaces/:ws/org-chart", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		chart, err := hStore.GetOrgChart(c.Context(), ws)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(chart)
	})

	api.Put("/workspaces/:ws/org-chart/reports-to", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_org_chart"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		var body struct {
			SubordinateID string `json:"subordinate_id"`
			ManagerID     string `json:"manager_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		edge, err := hStore.SetManager(c.Context(), ws, body.SubordinateID, body.ManagerID, p.ID)
		if err != nil {
			switch {
			case errors.Is(err, org.ErrOrgCycle):
				return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "org_cycle_detected"})
			case errors.Is(err, org.ErrInvalidInput):
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			default:
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		emitAudit(c, ws, p.ID, "org.hierarchy.set_manager", edge.SubordinateID+"->"+edge.ManagerID)
		return c.JSON(fiber.Map{"edge": edge})
	})

	api.Delete("/workspaces/:ws/org-chart/reports-to/:subordinateId", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_org_chart"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		if err := hStore.RemoveManager(c.Context(), ws, c.Params("subordinateId")); err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "reporting_edge_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.hierarchy.remove_manager", c.Params("subordinateId"))
		return c.JSON(fiber.Map{"ok": true})
	})

	// ---- Invites ----
	api.Get("/workspaces/:ws/invites", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := hStore.ListInvites(c.Context(), ws)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "invites": items})
	})

	api.Post("/workspaces/:ws/invites", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_create_invites"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		var body struct {
			AllowedJoinTypes string   `json:"allowed_join_types"`
			DefaultRole      string   `json:"default_role"`
			DefaultGrants    []string `json:"default_grants"`
			ExpiresInHours   int      `json:"expires_in_hours"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		hrs := body.ExpiresInHours
		if hrs <= 0 || hrs > 720 {
			hrs = 72
		}
		inv, rawToken, err := hStore.CreateInvite(c.Context(), org.WorkspaceInvite{
			WorkspaceID:      ws,
			AllowedJoinTypes: body.AllowedJoinTypes,
			DefaultRole:      body.DefaultRole,
			DefaultGrants:    body.DefaultGrants,
			ExpiresAt:        time.Now().UTC().Add(time.Duration(hrs) * time.Hour),
			InvitedBy:        p.ID,
		})
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.invite.create", inv.ID+":"+inv.AllowedJoinTypes+":"+inv.DefaultRole)
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"invite":     inv,
			"token":      rawToken, // returned ONCE; only SHA-256 hash stored at rest
			"invite_url": "/admin/invites/" + rawToken,
		})
	})

	api.Post("/workspaces/:ws/invites/:id/revoke", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_revoke_invites"})
		}
		if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
		}
		if err := hStore.RevokeInvite(c.Context(), ws, c.Params("id")); err != nil {
			if errors.Is(err, org.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "invite_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "org.invite.revoke", c.Params("id"))
		return c.JSON(fiber.Map{"ok": true})
	})

	api.Post("/invites/:token/accept", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			RequestType   string `json:"request_type"`
			PrincipalID   string `json:"principal_id"`
			EmailSnapshot string `json:"email_snapshot"`
			AgentName     string `json:"agent_name"`
			Capabilities  string `json:"capabilities"`
		}
		_ = c.Bind().Body(&body)

		reqType := strings.TrimSpace(body.RequestType)
		if p.Kind == auth.KindAgent {
			// Agents can never accept an invite as a human to bypass join-request approval.
			if reqType != "" && reqType != "agent" {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_accept_as_human"})
			}
			reqType = "agent"
		} else {
			if reqType == "" {
				reqType = "human"
			}
			if reqType != "human" && reqType != "agent" {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_request_type"})
			}
		}

		// Always bind the accepted principal to the verified caller so callers cannot
		// enroll arbitrary principals or forge audit attribution.
		bodyPID := strings.TrimSpace(body.PrincipalID)
		if bodyPID != "" && bodyPID != p.ID {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "principal_mismatch"})
		}
		pid := p.ID

		email := strings.TrimSpace(body.EmailSnapshot)
		if email == "" || p.Kind == auth.KindHuman && p.Email != "" {
			email = p.Email
		}
		jr, inv, err := hStore.AcceptInvite(c.Context(), c.Params("token"), org.AcceptInviteInput{
			RequestType:   reqType,
			PrincipalID:   pid,
			EmailSnapshot: email,
			AgentName:     body.AgentName,
			Capabilities:  body.Capabilities,
		})
		if err != nil {
			if errors.Is(err, org.ErrInviteInvalid) {
				return c.Status(http.StatusGone).JSON(fiber.Map{"error": "invite_invalid_or_consumed"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		// Auto-activate human membership ONLY when a verified human accepted a human invite.
		if p.Kind == auth.KindHuman && jr.RequestType == "human" && memberStore != nil && jr.PrincipalID != "" {
			_, _ = memberStore.UpsertMember(c.Context(), org.WorkspaceMembership{
				WorkspaceID:   inv.WorkspaceID,
				PrincipalKind: "human",
				PrincipalID:   jr.PrincipalID,
				Role:          inv.DefaultRole,
				Status:        org.StatusActive,
				AddedBy:       inv.InvitedBy,
			})
		}
		emitAudit(c, inv.WorkspaceID, pid, "org.invite.accept", inv.ID+":"+jr.ID+":"+jr.Status)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"join_request": jr})
	})

	// ---- Join Requests ----
	api.Get("/workspaces/:ws/join-requests", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := hStore.ListJoinRequests(c.Context(), ws, strings.TrimSpace(c.Query("status")))
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "join_requests": items})
	})

	reviewHandler := func(approve bool) fiber.Handler {
		return func(c fiber.Ctx) error {
			p, ws, ok := requireWs(c)
			if !ok {
				return nil
			}
			if p.Kind != auth.KindHuman {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_review_join_requests"})
			}
			if !isWorkspaceOrgAdmin(c.Context(), p, ws, memberStore) {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "org_admin_required"})
			}
			jr, claimSecret, err := hStore.ReviewJoinRequest(c.Context(), ws, c.Params("id"), approve, p.ID)
			if err != nil {
				switch {
				case errors.Is(err, org.ErrNotFound):
					return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "join_request_not_found"})
				case errors.Is(err, org.ErrJoinAlreadyFinal):
					return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "join_request_already_reviewed"})
				default:
					return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
				}
			}
			action := "org.join_request.reject"
			if approve {
				action = "org.join_request.approve"
			}
			emitAudit(c, ws, p.ID, action, jr.ID)
			resp := fiber.Map{"join_request": jr}
			if claimSecret != "" {
				resp["claim_secret"] = claimSecret
			}
			return c.JSON(resp)
		}
	}

	api.Post("/workspaces/:ws/join-requests/:id/approve", reviewHandler(true))
	api.Post("/workspaces/:ws/join-requests/:id/reject", reviewHandler(false))
}
