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
	"github.com/aegis/aegis/internal/workspace"
	"github.com/gofiber/fiber/v3"
)

var (
	suspendedMu         sync.RWMutex
	suspendedPrincipals = map[string]bool{}
	revokedSessions     = map[string]bool{}
	// suspensions counts the changes made by this process.
	suspensions int

	adminStoreMu       sync.RWMutex
	adminPrincipalSt   identity.PrincipalStore = identity.NewMemoryPrincipalStore()
	adminTokenSt       capability.TokenStore   = capability.NewMemoryTokenStore()
	adminWorkspaceSt   workspace.Store         = workspace.NewMemoryStore()
	adminPrincipalKind                         = "memory"
	adminTokenKind                             = "memory"
	adminWorkspaceKind                         = "memory"
)

// SetAdminWorkspaceStore configures the backing store (Postgres 0032 in prod,
// memory fallback otherwise) for /api/v1/workspaces routes.
func SetAdminWorkspaceStore(s workspace.Store) {
	adminStoreMu.Lock()
	defer adminStoreMu.Unlock()
	if s == nil {
		adminWorkspaceSt = workspace.NewMemoryStore()
		adminWorkspaceKind = "memory"
		return
	}
	adminWorkspaceSt = s
	if _, isMem := s.(*workspace.MemoryStore); isMem {
		adminWorkspaceKind = "memory"
	} else {
		adminWorkspaceKind = "postgres"
	}
}

func getAdminWorkspaceStore() workspace.Store {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminWorkspaceSt
}

func adminWorkspaceStorageKind() string {
	adminStoreMu.RLock()
	defer adminStoreMu.RUnlock()
	return adminWorkspaceKind
}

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
	suspensions++
	if suspended {
		suspendedPrincipals[id] = true
	} else {
		delete(suspendedPrincipals, id)
	}
}

// RefreshSuspendedPrincipals replaces the suspensions with those that list reads
// from the database, where every gateway writes them. A change made here while
// list was reading wins; the next refresh sees it in the database.
func RefreshSuspendedPrincipals(list func() ([]string, error)) error {
	suspendedMu.RLock()
	before := suspensions
	suspendedMu.RUnlock()
	ids, err := list()
	if err != nil {
		return err
	}
	next := make(map[string]bool, len(ids))
	for _, id := range ids {
		next[id] = true
	}
	suspendedMu.Lock()
	defer suspendedMu.Unlock()
	if suspensions == before {
		suspendedPrincipals = next
	}
	return nil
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

func registerAdminConsoleDataRoutes(api fiber.Router, ledger audit.Ledger) {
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
		wsStore := getAdminWorkspaceStore()
		for _, wsID := range p.Workspaces {
			wsID = strings.TrimSpace(wsID)
			if wsID == "" {
				continue
			}
			_ = wsStore.Ensure(c.Context(), workspace.Record{
				ID:           wsID,
				DisplayName:  wsID,
				DataSourceID: "pg-main",
				LLMMode:      workspace.LLMModeHybrid,
			})
		}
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

	api.Put("/principals/:id/roles-tags", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := strings.TrimSpace(c.Params("id"))
		var body struct {
			Roles []string `json:"roles"`
			Tags  []string `json:"tags"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		setter, ok := getAdminPrincipalStore().(identity.RolesTagsSetter)
		if !ok {
			return c.Status(fiber.StatusNotImplemented).JSON(fiber.Map{"error": "roles/tags storage unavailable"})
		}
		rec, err := setter.SetRolesTags(c.Context(), id, body.Roles, body.Tags)
		if errors.Is(err, identity.ErrPrincipalNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "principal not found"})
		}
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "principal.invalid_roles_tags"})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "principal.roles_tags.update", "")
		return c.JSON(rec)
	})

	registerInterventionsRoute(api)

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
		items, err := getAdminWorkspaceStore().List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "storage": adminWorkspaceStorageKind()})
	})

	api.Post("/workspaces", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		var body struct {
			ID           string `json:"id"`
			DisplayName  string `json:"display_name"`
			DataSourceID string `json:"datasource_id"`
			LLMMode      string `json:"llm_mode"`
			Description  string `json:"description"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		body.ID = strings.TrimSpace(body.ID)
		body.DisplayName = strings.TrimSpace(body.DisplayName)
		body.DataSourceID = strings.TrimSpace(body.DataSourceID)
		body.LLMMode = strings.TrimSpace(body.LLMMode)
		body.Description = strings.TrimSpace(body.Description)
		if body.ID == "" || body.DisplayName == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "id and display_name are required"})
		}
		if err := workspace.ValidateWorkspaceID(body.ID); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "workspace.invalid_id"})
		}
		if body.DataSourceID == "" {
			body.DataSourceID = "pg-main"
		}
		if body.LLMMode == "" {
			body.LLMMode = workspace.LLMModeHybrid
		}
		if err := workspace.ValidateLLMMode(body.LLMMode); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "workspace.invalid_llm_mode"})
		}
		rec, err := getAdminWorkspaceStore().Create(c.Context(), workspace.Record{
			ID:           body.ID,
			DisplayName:  body.DisplayName,
			DataSourceID: body.DataSourceID,
			LLMMode:      body.LLMMode,
			Description:  body.Description,
		})
		if errors.Is(err, workspace.ErrAlreadyExists) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "workspace already exists", "code": "workspace.exists"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "workspace.register", rec.ID)
		return c.Status(fiber.StatusCreated).JSON(rec)
	})

	api.Patch("/workspaces/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		id := c.Params("id")
		var patch workspace.Patch
		if err := c.Bind().Body(&patch); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		rec, err := getAdminWorkspaceStore().Update(c.Context(), id, patch)
		if errors.Is(err, workspace.ErrNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "workspace not found", "code": "workspace.not_found"})
		}
		if errors.Is(err, workspace.ErrInvalidLLMMode) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error(), "code": "workspace.invalid_llm_mode"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "workspace.update", rec.ID)
		return c.JSON(rec)
	})

	api.Post("/workspaces/:id/archive", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		rec, err := getAdminWorkspaceStore().SetArchived(c.Context(), c.Params("id"), true)
		if errors.Is(err, workspace.ErrNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "workspace not found", "code": "workspace.not_found"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "workspace.archive", rec.ID)
		return c.JSON(rec)
	})

	api.Post("/workspaces/:id/unarchive", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		actor, _ := auth.PrincipalFrom(c)
		rec, err := getAdminWorkspaceStore().SetArchived(c.Context(), c.Params("id"), false)
		if errors.Is(err, workspace.ErrNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "workspace not found", "code": "workspace.not_found"})
		}
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		appendPrincipalAudit(c.Context(), ledger, actor.ID, "workspace.unarchive", rec.ID)
		return c.JSON(rec)
	})

	registerWorkspaceLeaseRoutes(api)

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
