package router

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/memory"
	"github.com/gofiber/fiber/v3"
)

// RegisterMemoryControlPlaneRoutes mounts Wave Mem-1 endpoints under /api/v1:
//   - GET/POST /workspaces/:ws/memories
//   - PATCH /workspaces/:ws/memories/:id
//   - POST /workspaces/:ws/memories/hydrate
//   - POST /workspaces/:ws/memories/curate
//   - GET/PUT /workspaces/:ws/memory-bindings
func RegisterMemoryControlPlaneRoutes(api fiber.Router, store memory.Store, ledger audit.Ledger) {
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

	api.Get("/workspaces/:ws/memories", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		limit, _ := strconv.Atoi(c.Query("limit", "100"))
		items, err := store.ListEntries(c.Context(), memory.ListFilter{
			WorkspaceID:     ws,
			ScopeKind:       strings.TrimSpace(c.Query("scope_kind")),
			ScopeID:         strings.TrimSpace(c.Query("scope_id")),
			Query:           strings.TrimSpace(c.Query("q")),
			IncludeArchived: strings.EqualFold(c.Query("include_archived"), "true"),
			Limit:           limit,
		})
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "memories": items})
	})

	api.Post("/workspaces/:ws/memories", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var body memory.MemoryEntry
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		body.WorkspaceID = ws
		body.CreatedBy = p.ID
		if p.Kind == auth.KindHuman {
			body.UserSaved = true
		}
		if body.Provenance.ActorID == "" {
			body.Provenance.ActorID = p.ID
		}
		saved, err := store.CreateEntry(c.Context(), body)
		if err != nil {
			if errors.Is(err, memory.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "memory.entry.create", saved.ID+":"+saved.ScopeKind+":"+saved.ScopeID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"memory": saved})
	})

	api.Patch("/workspaces/:ws/memories/:id", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var body memory.PatchEntryInput
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if body.Locked != nil && p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_change_lock"})
		}
		saved, err := store.PatchEntry(c.Context(), ws, c.Params("id"), body)
		if err != nil {
			if errors.Is(err, memory.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "memory_not_found"})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "memory.entry.patch", saved.ID)
		return c.JSON(fiber.Map{"memory": saved})
	})

	api.Post("/workspaces/:ws/memories/hydrate", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var req memory.HydrateRequest
		_ = c.Bind().Body(&req)
		req.WorkspaceID = ws
		entries, err := store.ListEntries(c.Context(), memory.ListFilter{
			WorkspaceID:     ws,
			IncludeArchived: false,
			Limit:           500,
		})
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		bindings, err := store.ListBindings(c.Context(), ws)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		resolved := memory.ResolveBinding(bindings, ws, req.FactoryID, req.AgentID)
		res := memory.BuildPreRunMemoryBlock(entries, resolved, req)
		touchIDs := make([]string, 0, len(res.IncludedEntries))
		for _, e := range res.IncludedEntries {
			touchIDs = append(touchIDs, e.ID)
		}
		_ = store.TouchEntries(c.Context(), ws, touchIDs)
		return c.JSON(res)
	})

	api.Post("/workspaces/:ws/memories/curate", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var body struct {
			ScopeKind string `json:"scope_kind"`
			ScopeID   string `json:"scope_id"`
			MaxActive int    `json:"max_active"`
		}
		_ = c.Bind().Body(&body)
		if body.MaxActive <= 0 {
			body.MaxActive = 50
		}
		res, err := memory.RunLRUCuration(c.Context(), store, ws, strings.TrimSpace(body.ScopeKind), strings.TrimSpace(body.ScopeID), body.MaxActive)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "memory.lru.curate", ws+":"+body.ScopeKind+":"+strconv.Itoa(res.ArchivedCount))
		return c.JSON(res)
	})

	api.Get("/workspaces/:ws/memory-bindings", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := store.ListBindings(c.Context(), ws)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "bindings": items})
	})

	api.Put("/workspaces/:ws/memory-bindings", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_memory_binding"})
		}
		var body memory.MemoryBinding
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		body.WorkspaceID = ws
		body.UpdatedBy = p.ID
		saved, err := store.UpsertBinding(c.Context(), body)
		if err != nil {
			if errors.Is(err, memory.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "memory.binding.upsert", saved.TargetKind+":"+saved.TargetID+"->"+saved.ProviderKey)
		return c.JSON(fiber.Map{"binding": saved})
	})
}
