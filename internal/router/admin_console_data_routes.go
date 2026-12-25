package router

import (
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/identity"
	"github.com/gofiber/fiber/v3"
)

var (
	suspendedMu         sync.RWMutex
	suspendedPrincipals = map[string]bool{}
	revokedSessions     = map[string]bool{}
)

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

type adminPrincipalRecord struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	DisplayName string   `json:"display_name"`
	Flags       []string `json:"flags"`
	Suspended   bool     `json:"suspended"`
}

type adminWorkspaceRecord struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	DataSourceID string `json:"datasource_id"`
}

// registerAdminConsoleDataRoutes mounts the /api/v1/principals and
// /api/v1/workspaces endpoints consumed by the Admin Console SPA.
// All routes require a valid Bearer token (from the parent /api/v1 group)
// plus the agent.admin.console flag.
func registerAdminConsoleDataRoutes(api fiber.Router, ledger audit.Ledger) {
	var mu sync.RWMutex
	principals := map[string]*adminPrincipalRecord{}
	workspaces := map[string]*adminWorkspaceRecord{}

	ensureCaller := func(c fiber.Ctx) {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if _, exists := principals[p.ID]; !exists {
			name := p.DisplayName
			if name == "" {
				name = p.Email
			}
			if name == "" {
				name = p.ID
			}
			flags := append([]string{}, p.Flags...)
			principals[p.ID] = &adminPrincipalRecord{
				ID:          p.ID,
				Kind:        string(p.Kind),
				DisplayName: name,
				Flags:       flags,
				Suspended:   false,
			}
		}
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
	}

	api.Get("/principals", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		mu.RLock()
		items := make([]adminPrincipalRecord, 0, len(principals))
		for _, rec := range principals {
			cp := *rec
			cp.Flags = append([]string{}, rec.Flags...)
			items = append(items, cp)
		}
		mu.RUnlock()
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		return c.JSON(fiber.Map{"items": items})
	})

	api.Post("/principals/:id/suspend", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		id := c.Params("id")
		var body struct {
			Reason string `json:"reason"`
		}
		_ = c.Bind().Body(&body)
		mu.Lock()
		rec, ok := principals[id]
		if !ok {
			rec = &adminPrincipalRecord{ID: id, Kind: "agent", DisplayName: id, Flags: []string{}}
			principals[id] = rec
		}
		rec.Suspended = true
		SetPrincipalSuspended(id, true)
		out := *rec
		out.Flags = append([]string{}, rec.Flags...)
		mu.Unlock()
		if ledger != nil {
			actor, _ := auth.PrincipalFrom(c)
			_, _ = ledger.Append(c.Context(), audit.Event{
				PrincipalID: actor.ID,
				Action:      "principal.suspend",
				Outcome:     "ok",
			})
		}
		return c.JSON(out)
	})

	api.Post("/principals/:id/flags", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		id := c.Params("id")
		var body struct {
			Flag string `json:"flag"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Flag) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "flag is required"})
		}
		flag := strings.TrimSpace(body.Flag)
		mu.Lock()
		rec, ok := principals[id]
		if !ok {
			rec = &adminPrincipalRecord{ID: id, Kind: "agent", DisplayName: id, Flags: []string{}}
			principals[id] = rec
		}
		has := false
		for _, f := range rec.Flags {
			if f == flag {
				has = true
				break
			}
		}
		if !has {
			rec.Flags = append(rec.Flags, flag)
		}
		out := *rec
		out.Flags = append([]string{}, rec.Flags...)
		mu.Unlock()
		return c.JSON(out)
	})

	api.Delete("/principals/:id/flags/:flag", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		id := c.Params("id")
		flag, err := url.PathUnescape(c.Params("flag"))
		if err != nil {
			flag = c.Params("flag")
		}
		mu.Lock()
		rec, ok := principals[id]
		if !ok {
			mu.Unlock()
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "principal not found"})
		}
		next := make([]string, 0, len(rec.Flags))
		for _, f := range rec.Flags {
			if f != flag {
				next = append(next, f)
			}
		}
		rec.Flags = next
		out := *rec
		out.Flags = append([]string{}, rec.Flags...)
		mu.Unlock()
		return c.JSON(out)
	})

	api.Get("/workspaces", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ensureCaller(c)
		mu.RLock()
		items := make([]adminWorkspaceRecord, 0, len(workspaces))
		for _, rec := range workspaces {
			items = append(items, *rec)
		}
		mu.RUnlock()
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
		mu.Lock()
		workspaces[rec.ID] = rec
		mu.Unlock()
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
