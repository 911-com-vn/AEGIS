package router

import (
	"errors"
	"net/http"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

// RegisterExternalAgentRoutes mounts BYOA External Agent routes (DF-11..DF-13).
// Feature-gated by svc.Flags.Enabled (new admission) and DrainWhileDisabled (reconcile).
func RegisterExternalAgentRoutes(api fiber.Router, svc *externalagent.Service) {
	if api == nil || svc == nil {
		return
	}
	g := api.Group("/external-agents")

	g.Post("/", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			DisplayName string `json:"display_name"`
			EndpointURL string `json:"endpoint_url"`
			AuthKind    string `json:"auth_kind"`
			SecretRef   string `json:"secret_ref"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if body.WorkspaceID == "" || !p.HasWorkspaceAccess(body.WorkspaceID) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "workspace_forbidden"})
		}
		h, rev, err := svc.Create(body.WorkspaceID, body.DisplayName, body.EndpointURL, body.AuthKind, body.SecretRef, p.ID)
		if errors.Is(err, externalagent.ErrDisabled) {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": err.Error()})
		}
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"agent": h, "revision": rev})
	})

	g.Put("/:id/connection", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.Get(c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		var body struct {
			ExpectedRevisionNo int    `json:"expected_revision_no"`
			EndpointURL        string `json:"endpoint_url"`
			AuthKind           string `json:"auth_kind"`
			SecretRef          string `json:"secret_ref"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		h, rev, err := svc.SaveConnection(c.Params("id"), body.ExpectedRevisionNo, body.EndpointURL, body.AuthKind, body.SecretRef, p.ID)
		if errors.Is(err, externalagent.ErrRevisionConflict) {
			// DF-11: return 409 error envelope without leaking latest config snapshot.
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "conflict", "message": "reload latest revision before retrying"})
		}
		if errors.Is(err, redact.ErrDestinationChangeRequiresCredential) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		if errors.Is(err, externalagent.ErrNotFound) || errors.Is(err, externalagent.ErrTombstoned) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"agent": h, "revision": rev})
	})

	g.Post("/verify", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			EndpointURL string `json:"endpoint_url"`
		}
		if err := c.Bind().Body(&body); err != nil || body.EndpointURL == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "endpoint_url required"})
		}
		card, err := svc.VerifyAgentCard(c.Context(), body.EndpointURL)
		if err != nil {
			return c.Status(http.StatusBadGateway).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"ok": true, "card": card})
	})

	g.Post("/:id/rebind", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.Get(c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		h, err := svc.Rebind(c.Params("id"))
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"agent": h})
	})

	g.Delete("/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.Get(c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if err := svc.Delete(c.Params("id")); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.SendStatus(http.StatusNoContent)
	})
}
