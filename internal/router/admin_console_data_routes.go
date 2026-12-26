package router

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/identity"
	"github.com/gofiber/fiber/v3"
)

var (
	suspendedMu         sync.RWMutex
	suspendedPrincipals = map[string]bool{}
	revokedSessions     = map[string]bool{}

	adminStoreMu       sync.RWMutex
	adminPrincipalSt   identity.PrincipalStore = identity.NewMemoryPrincipalStore()
	adminTokenSt       capability.TokenStore   = capability.NewMemoryTokenStore()
	adminPrincipalKind                         = "memory"
	adminTokenKind                             = "memory"
)

// SetAdminPrincipalStore configures the backing store (Postgres 0031 in prod,
// memory fallback otherwise) for /api/v1/principals routes.
func SetAdminPrincipalStore(s identity.PrincipalStore) {
	adminStoreMu.Lock()
	defer adminStoreMu.Unlock()
	if s == nil {
		adminPrincipalSt = identity.NewMemoryPrincipalStore()
		adminPrincipalKind = "memory"
		return
	}
	adminPrincipalSt = s
	if _, isMem := s.(*identity.MemoryPrincipalStore); isMem {
		adminPrincipalKind = "memory"
	} else {
		adminPrincipalKind = "postgres"
	}
}

func getAdminPrincipalStore() identity.PrincipalStore {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminPrincipalSt
}

func adminPrincipalStorageKind() string {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminPrincipalKind
}

// SetAdminTokenStore configures the backing store (Postgres 0006+0008 in prod,
// memory fallback otherwise) for /api/v1/principals/:id/tokens routes.
func SetAdminTokenStore(s capability.TokenStore) {
	adminStoreMu.Lock()
	defer adminStoreMu.Unlock()
	if s == nil {
		adminTokenSt = capability.NewMemoryTokenStore()
		adminTokenKind = "memory"
		return
	}
	adminTokenSt = s
	if _, isMem := s.(*capability.MemoryTokenStore); isMem {
		adminTokenKind = "memory"
	} else {
		adminTokenKind = "postgres"
	}
}

func getAdminTokenStore() capability.TokenStore {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminTokenSt
}

func adminTokenStorageKind() string {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminTokenKind
}

// IsSessionRevoked reports whether sid was recorded as revoked in the
// persisted non-secret state snapshot (#38).
func IsSessionRevoked(sid string) bool {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return false
	}
	suspendedMu.RLock()
	defer suspendedMu.RUnlock()
	return revokedSessions[sid]
}

// RevokeSessionID records sid as revoked in the in-memory revocation table.
func RevokeSessionID(sid string) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	suspendedMu.Lock()
	revokedSessions[sid] = true
	suspendedMu.Unlock()
}

// SnapshotRevokedIDs returns copies of currently suspended principals and revoked sessions.
func SnapshotRevokedIDs() (sessions, principals []string) {
	suspendedMu.RLock()
	defer suspendedMu.RUnlock()
	for s := range revokedSessions {
		sessions = append(sessions, s)
	}
	for p := range suspendedPrincipals {
		principals = append(principals, p)
	}
	sort.Strings(sessions)
	sort.Strings(principals)
	return sessions, principals
}

// IsPrincipalSuspended reports whether id is currently suspended in the admin
// registry (F17-Δ4 #2: checked both at POST /api/v1/runs and before dispatch).
func IsPrincipalSuspended(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	suspendedMu.RLock()
	defer suspendedMu.RUnlock()
	return suspendedPrincipals[id]
}

// SetPrincipalSuspended updates the suspension flag for id.
func SetPrincipalSuspended(id string, suspended bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	suspendedMu.Lock()
	defer suspendedMu.Unlock()
	if suspended {
		suspendedPrincipals[id] = true
	} else {
		delete(suspendedPrincipals, id)
	}
}

type adminWorkspaceRecord struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	DataSourceID string `json:"datasource_id"`
}

func appendPrincipalAudit(ctx context.Context, ledger audit.Ledger, actorID, action, wsID string) {
	if ledger == nil {
		return
	}
	_, _ = ledger.Append(ctx, audit.Event{
		WorkspaceID: wsID,
		PrincipalID: actorID,
		Action:      action,
		Outcome:     "ok",
	})
}

// registerAdminConsoleDataRoutes mounts the /api/v1/principals and
// /api/v1/workspaces endpoints consumed by the Admin Console SPA.
// All routes require a valid Bearer token (from the parent /api/v1 group)
// plus the agent.admin.console flag.
func registerAdminConsoleDataRoutes(api fiber.Router, ledger audit.Ledger) {
	var wsMu sync.RWMutex
	workspaces := map[string]*adminWorkspaceRecord{}

	ensureCaller := func(c fiber.Ctx) {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return
		}
		store := getAdminPrincipalStore()
		if _, err := store.Get(c.Context(), p.ID); errors.Is(err, identity.ErrPrincipalNotFound) {
			name := p.DisplayName
			if name == "" {
				name = p.Email
			}
			if name == "" {
				name = p.ID
			}
			kind := string(p.Kind)
			if kind == "" {
				kind = "human"
			}
			_, _ = store.Upsert(c.Context(), identity.PrincipalRecord{
				ID:          p.ID,
				Kind:        kind,
				DisplayName: name,
				Email:       p.Email,
				Workspaces:  append([]string{}, p.Workspaces...),
				Flags:       append([]string{}, p.Flags...),
				Suspended:   IsPrincipalSuspended(p.ID),
			})
		}
		wsMu.Lock()
		for _, wsID := range p.Workspaces {
			wsID = strings.TrimSpace(wsID)
			if wsID == "" {
				continue
			}
			if _, exists := workspaces[wsID]; !exists {
				workspaces[wsID] = &adminWorkspaceRecord{
					ID:           wsID,
					DisplayName:  wsID,
					DataSourceID: "pg-main",
				}
			}
		}
		wsMu.Unlock()
	}

	api.Get("/principals", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		store := getAdminPrincipalStore()
		items, err := store.List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		for i := range items {
			if IsPrincipalSuspended(items[i].ID) {
				items[i].Suspended = true
			}
		}
		return c.JSON(fiber.Map{"items": items, "storage": adminPrincipalStorageKind()})
	})

	api.Post("/principals", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		var body struct {
			ID          string   `json:"id"`
			Kind        string   `json:"kind"`
			DisplayName string   `json:"display_name"`
			Email       string   `json:"email"`
			DeptID      string   `json:"dept_id"`
			Workspaces  []string `json:"workspaces"`
			Flags       []string `json:"flags"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		body.ID = strings.TrimSpace(body.ID)
		body.Kind = strings.TrimSpace(body.Kind)
		if body.Kind == "" {
			if strings.HasPrefix(body.ID, "agt_") {
				body.Kind = "agent"
			} else {
				body.Kind = "human"
			}
		}
		if err := identity.ValidatePrincipalID(body.ID, body.Kind); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "principal.invalid_id"})
		}
		if strings.TrimSpace(body.DisplayName) == "" {
			body.DisplayName = body.ID
		}
		store := getAdminPrincipalStore()
		rec, err := store.Upsert(c.Context(), identity.PrincipalRecord{
			ID:          body.ID,
			Kind:        body.Kind,
			DisplayName: strings.TrimSpace(body.DisplayName),
			Email:       strings.TrimSpace(body.Email),
			DeptID:      strings.TrimSpace(body.DeptID),
			Workspaces:  body.Workspaces,
			Flags:       body.Flags,
			Suspended:   IsPrincipalSuspended(body.ID),
		})
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		ws := ""
		if len(rec.Workspaces) > 0 {
			ws = rec.Workspaces[0]
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.create", ws)
		return c.Status(fiber.StatusCreated).JSON(rec)
	})

	api.Post("/principals/:id/suspend", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := strings.TrimSpace(c.Params("id"))
		if actor.ID != "" && actor.ID == id {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error": "cannot suspend your own principal",
				"code":  "principal.self_suspend",
			})
		}
		var body struct {
			Reason string `json:"reason"`
		}
		_ = c.Bind().Body(&body)
		reason := strings.TrimSpace(body.Reason)
		if reason == "" {
			reason = "admin console suspend"
		}
		store := getAdminPrincipalStore()
		rec, err := store.SetSuspended(c.Context(), id, true, reason, actor.ID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		SetPrincipalSuspended(id, true)
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.suspend", "")
		return c.JSON(rec)
	})

	api.Post("/principals/:id/unsuspend", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := strings.TrimSpace(c.Params("id"))
		var body struct {
			Reason string `json:"reason"`
		}
		_ = c.Bind().Body(&body)
		store := getAdminPrincipalStore()
		rec, err := store.SetSuspended(c.Context(), id, false, body.Reason, actor.ID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		SetPrincipalSuspended(id, false)
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.unsuspend", "")
		return c.JSON(rec)
	})

	api.Post("/principals/:id/flags", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := c.Params("id")
		var body struct {
			Flag string `json:"flag"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Flag) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "flag is required"})
		}
		flag := strings.TrimSpace(body.Flag)
		store := getAdminPrincipalStore()
		rec, err := store.GrantFlag(c.Context(), id, flag)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.flag.grant", "")
		return c.JSON(rec)
	})

	api.Delete("/principals/:id/flags/:flag", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := c.Params("id")
		flag, err := url.PathUnescape(c.Params("flag"))
		if err != nil {
			flag = c.Params("flag")
		}
		if actor.ID != "" && actor.ID == id && flag == "agent.admin.console" && c.Query("confirm") != "1" {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error": "refusing to revoke your own agent.admin.console flag without ?confirm=1",
				"code":  "principal.self_admin_revoke",
			})
		}
		store := getAdminPrincipalStore()
		rec, err := store.RevokeFlag(c.Context(), id, flag)
		if errors.Is(err, identity.ErrPrincipalNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "principal not found"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.flag.revoke", "")
		return c.JSON(rec)
	})

	// Capability token listing, human-only delegation, and revocation (§4.2 / S9).
	registerPrincipalTokenRoutes(api, ledger)

	api.Get("/workspaces", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		wsMu.RLock()
		items := make([]adminWorkspaceRecord, 0, len(workspaces))
		for _, rec := range workspaces {
			items = append(items, *rec)
		}
		wsMu.RUnlock()
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		return c.JSON(fiber.Map{"items": items})
	})

	api.Post("/workspaces", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		var body struct {
			ID           string `json:"id"`
			DisplayName  string `json:"display_name"`
			DataSourceID string `json:"datasource_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		body.ID = strings.TrimSpace(body.ID)
		body.DisplayName = strings.TrimSpace(body.DisplayName)
		body.DataSourceID = strings.TrimSpace(body.DataSourceID)
		if body.ID == "" || body.DisplayName == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "id and display_name are required"})
		}
		if body.DataSourceID == "" {
			body.DataSourceID = "pg-main"
		}
		rec := &adminWorkspaceRecord{
			ID:           body.ID,
			DisplayName:  body.DisplayName,
			DataSourceID: body.DataSourceID,
		}
		wsMu.Lock()
		workspaces[rec.ID] = rec
		wsMu.Unlock()
		if ledger != nil {
			actor, _ := auth.PrincipalFrom(c)
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: rec.ID,
				PrincipalID: actor.ID,
				Action:      "workspace.register",
				Outcome:     "ok",
			})
		}
		return c.Status(fiber.StatusCreated).JSON(*rec)
	})

	// F17-Δ7 #15: Account switch preflight check verifying no connectors remain bound to another owner.
	api.Post("/principals/switch-check", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			NextUserID string                    `json:"next_user_id"`
			Bound      []identity.BoundConnector `json:"bound"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		blocked, reason := identity.CheckAccountSwitchBlocked(body.Bound, body.NextUserID)
		if blocked {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"blocked": true, "reason": reason})
		}
		return c.JSON(fiber.Map{"blocked": false})
	})
}
