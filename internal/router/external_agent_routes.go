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
// Backed by PostgreSQL 0077 when svc.Store is wired in gatewayd.
func RegisterExternalAgentRoutes(api fiber.Router, svc *externalagent.Service) {
	if api == nil || svc == nil {
		return
	}
	g := api.Group("/external-agents")

	g.Get("/status", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		storage := "memory"
		if svc.Store != nil {
			storage = "postgres"
		}
		return c.JSON(fiber.Map{
			"storage":              storage,
			"enabled":              svc.Flags.Enabled,
			"drain_while_disabled": svc.Flags.DrainWhileDisabled,
			"allow_new_admission":  svc.Flags.AllowNewAdmission(),
			"allow_reconcile":      svc.Flags.AllowReconcile(),
		})
	})

	g.Get("/", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		items, err := svc.ListCtx(c.Context(), p.Workspaces)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "postgres_backed": svc.Store != nil})
	})

	g.Get("/reconcile/pending", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		if !svc.Flags.AllowReconcile() {
			return c.JSON(fiber.Map{"items": []externalagent.Invocation{}, "allow_reconcile": false})
		}
		items, err := svc.ListPendingReconcileCtx(c.Context(), 50)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		visible := make([]externalagent.Invocation, 0, len(items))
		for _, inv := range items {
			if p.HasWorkspaceAccess(inv.WorkspaceID) {
				visible = append(visible, inv)
			}
		}
		return c.JSON(fiber.Map{"items": visible, "allow_reconcile": true})
	})

	g.Get("/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		rev, _ := svc.GetActiveRevisionCtx(c.Context(), cur.ID)
		return c.JSON(fiber.Map{"agent": cur, "revision": rev})
	})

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
		h, rev, err := svc.CreateCtx(c.Context(), body.WorkspaceID, body.DisplayName, body.EndpointURL, body.AuthKind, body.SecretRef, p.ID)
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
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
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
		h, rev, err := svc.SaveConnectionCtx(c.Context(), c.Params("id"), body.ExpectedRevisionNo, body.EndpointURL, body.AuthKind, body.SecretRef, p.ID)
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
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		h, err := svc.RebindCtx(c.Context(), c.Params("id"))
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"agent": h})
	})

	g.Post("/:id/invocations", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		var body struct {
			IdempotencyKey string `json:"idempotency_key"`
			RemoteTaskID   string `json:"remote_task_id"`
			LocalWaitState string `json:"local_wait_state"`
			InputTokens    *int   `json:"input_tokens"`
			OutputTokens   *int   `json:"output_tokens"`
		}
		if err := c.Bind().Body(&body); err != nil || body.IdempotencyKey == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "idempotency_key required"})
		}
		inv, err := svc.CreateInvocationCtx(
			c.Context(), cur.ID, body.IdempotencyKey, body.RemoteTaskID,
			externalagent.LocalWaitState(body.LocalWaitState), body.InputTokens, body.OutputTokens,
		)
		if errors.Is(err, externalagent.ErrDisabled) {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": err.Error()})
		}
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"invocation": inv})
	})

	g.Get("/:id/invocations", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		items, rollup, err := svc.ListInvocationsCtx(c.Context(), cur.ID)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "rollup_tokens": rollup})
	})

	g.Post("/:id/invocations/:invId/callback", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if errors.Is(err, externalagent.ErrTombstoned) {
			return c.Status(http.StatusGone).JSON(fiber.Map{"error": err.Error()})
		}
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		var body struct {
			RemoteTaskState string `json:"remote_task_state"`
		}
		if err := c.Bind().Body(&body); err != nil || body.RemoteTaskState == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "remote_task_state required"})
		}
		if err := svc.HandleLateCallbackCtx(c.Context(), cur.ID, c.Params("invId"), body.RemoteTaskState); err != nil {
			if errors.Is(err, externalagent.ErrTombstoned) {
				return c.Status(http.StatusGone).JSON(fiber.Map{"error": err.Error()})
			}
			if errors.Is(err, externalagent.ErrDisabled) {
				return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"ok": true})
	})

	g.Get("/:id/invocations/:invId/retry-check", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		inv, err := svc.GetInvocationCtx(c.Context(), cur.ID, c.Params("invId"))
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if err := externalagent.CanRetrySend(inv); err != nil {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"allowed": false, "error": err.Error()})
		}
		return c.JSON(fiber.Map{"allowed": true})
	})

	g.Delete("/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		cur, err := svc.GetCtx(c.Context(), c.Params("id"))
		if err != nil || !p.HasWorkspaceAccess(cur.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if err := svc.DeleteCtx(c.Context(), c.Params("id"), p.ID); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.SendStatus(http.StatusNoContent)
	})
}
