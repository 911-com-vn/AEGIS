package router

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/serviceaccount"
	"github.com/gofiber/fiber/v3"
)

// RegisterServiceAccountRoutes mounts the admin API of service accounts (AG-21).
// POST /service-accounts with "token" set makes an account and its token in one
// step; `aegis connect` (AG-24) needs only that call.
func RegisterServiceAccountRoutes(api fiber.Router, store *serviceaccount.Store, ledger audit.Ledger) {
	if api == nil || store == nil {
		return
	}
	// people is the admin gate plus: no machine, whatever flags it carries.
	people := func(fn func(c fiber.Ctx, p auth.Principal) error) fiber.Handler {
		return factoryHandler(func(c fiber.Ctx) error {
			p, _ := auth.PrincipalFrom(c)
			if p.Kind != auth.KindHuman {
				return factoryHTTPError{http.StatusForbidden, "human_required"}
			}
			c.Set("Cache-Control", "no-store")
			return serviceAccountError(c, fn(c, p))
		})
	}
	record := func(ctx context.Context, by, workspaceID, action, detail string) {
		if ledger == nil {
			return
		}
		if _, err := ledger.Append(ctx, audit.Event{WorkspaceID: workspaceID, PrincipalID: by, Action: action, Outcome: "ok", Command: detail}); err != nil {
			log.Printf("router: audit of %s failed: %v", action, err)
		}
	}
	// load finds the account of the path and marks the request with its workspace.
	load := func(c fiber.Ctx, p auth.Principal) (serviceaccount.Account, error) {
		a, err := store.Get(c.Context(), c.Params("id"))
		if err == nil && serviceaccount.CheckManager(p, a.WorkspaceID) != nil {
			err = serviceaccount.ErrNotFound
		}
		c.Locals("audit.workspace_id", a.WorkspaceID)
		return a, err
	}
	const base = "/service-accounts"

	api.Get(base, authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		ws := c.Query("workspace_id")
		if ws == "" && len(p.Workspaces) > 0 {
			ws = p.Workspaces[0]
		}
		if err := serviceaccount.CheckManager(p, ws); err != nil {
			return err
		}
		items, err := store.List(c.Context(), ws)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items, "workspace_id": ws, "scopes": authz.ServiceAccountScopes})
	}))

	api.Post(base, authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		var req serviceaccount.CreateRequest
		if json.Unmarshal(c.Body(), &req) != nil {
			return serviceaccount.ErrInvalid
		}
		if req.WorkspaceID == "" && len(p.Workspaces) > 0 {
			req.WorkspaceID = p.Workspaces[0]
		}
		c.Locals("audit.workspace_id", req.WorkspaceID)
		a, token, err := store.Create(c.Context(), p, req)
		if err != nil {
			return err
		}
		record(c.Context(), p.ID, a.WorkspaceID, "service_account.create", a.ID)
		out := fiber.Map{"account": a}
		if token != nil {
			record(c.Context(), p.ID, a.WorkspaceID, "service_account.token.create", a.ID+" "+token.ID)
			out["token"] = token
		}
		return c.Status(http.StatusCreated).JSON(out)
	}))

	api.Put(base+"/assignments", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		var x serviceaccount.Assignment
		if json.Unmarshal(c.Body(), &x) != nil {
			return serviceaccount.ErrInvalid
		}
		ws, err := store.Assign(c.Context(), p, x)
		if err != nil {
			return err
		}
		c.Locals("audit.workspace_id", ws)
		record(c.Context(), p.ID, ws, "service_account.assign", x.TargetKind+" "+x.TargetID+" -> "+x.AccountID)
		return c.JSON(x)
	}))

	api.Get(base+"/:id", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		a, err := load(c, p)
		if err != nil {
			return err
		}
		return c.JSON(a)
	}))

	api.Patch(base+"/:id", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		var req serviceaccount.UpdateRequest
		if json.Unmarshal(c.Body(), &req) != nil {
			return serviceaccount.ErrInvalid
		}
		a, err := load(c, p)
		if err != nil {
			return err
		}
		if a, err = store.Update(c.Context(), p, a.ID, req); err != nil {
			return err
		}
		detail, _ := json.Marshal(req)
		record(c.Context(), p.ID, a.WorkspaceID, "service_account.update", a.ID+" "+string(detail))
		return c.JSON(a)
	}))

	api.Post(base+"/:id/tokens", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		var req serviceaccount.TokenRequest
		if len(c.Body()) > 0 && json.Unmarshal(c.Body(), &req) != nil {
			return serviceaccount.ErrInvalid
		}
		a, err := load(c, p)
		if err != nil {
			return err
		}
		token, err := store.CreateToken(c.Context(), p, a.ID, req)
		if err != nil {
			return err
		}
		record(c.Context(), p.ID, a.WorkspaceID, "service_account.token.create", a.ID+" "+token.ID)
		return c.Status(http.StatusCreated).JSON(token)
	}))

	api.Post(base+"/:id/tokens/:token/rotate", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		a, err := load(c, p)
		if err != nil {
			return err
		}
		token, err := store.RotateToken(c.Context(), p, a.ID, c.Params("token"))
		if err != nil {
			return err
		}
		record(c.Context(), p.ID, a.WorkspaceID, "service_account.token.rotate", a.ID+" "+c.Params("token")+" -> "+token.ID)
		return c.Status(http.StatusCreated).JSON(token)
	}))

	api.Delete(base+"/:id/tokens/:token", authz.RequireAdminFlag, people(func(c fiber.Ctx, p auth.Principal) error {
		a, err := load(c, p)
		if err != nil {
			return err
		}
		if err := store.RevokeToken(c.Context(), p, a.ID, c.Params("token")); err != nil {
			return err
		}
		record(c.Context(), p.ID, a.WorkspaceID, "service_account.token.revoke", a.ID+" "+c.Params("token"))
		return c.SendStatus(http.StatusNoContent)
	}))
}

func serviceAccountError(c fiber.Ctx, err error) error {
	for target, status := range map[error]int{
		serviceaccount.ErrNotFound: http.StatusNotFound, serviceaccount.ErrRevoked: http.StatusConflict,
		serviceaccount.ErrConflict: http.StatusConflict, serviceaccount.ErrForbidden: http.StatusForbidden,
		serviceaccount.ErrInvalid: http.StatusBadRequest,
	} {
		if errors.Is(err, target) {
			return c.Status(status).JSON(fiber.Map{"error": target.Error(), "detail": err.Error()})
		}
	}
	return err
}
