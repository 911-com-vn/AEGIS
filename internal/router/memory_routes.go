package router

import (
	"errors"
	"log"
	"net/http"
	"slices"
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

	// personOf is whose own memory the caller may see. A run gets the memory of
	// the person who started it in its prompt, not from here.
	personOf := func(p auth.Principal) string {
		if p.Kind != auth.KindHuman {
			return ""
		}
		return p.ID
	}
	// readable leaves out what no admin approved when an agent asks.
	readable := func(p auth.Principal, entries []memory.MemoryEntry) []memory.MemoryEntry {
		if p.Kind == auth.KindHuman {
			return entries
		}
		return slices.DeleteFunc(entries, func(e memory.MemoryEntry) bool { return e.Shared() && e.ApprovedBy == "" })
	}

	api.Get("/workspaces/:ws/memories", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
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
			UserID:          personOf(p),
		})
		if err != nil {
			log.Printf("memory: list failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "memories": readable(p, items)})
	})

	api.Post("/workspaces/:ws/memories", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		// P0-1: Dedicated create DTO — never bind ID, UseCount, UserSaved, Archived, CreatedAt.
		var dto struct {
			ScopeKind  string            `json:"scope_kind"`
			ScopeID    string            `json:"scope_id"`
			TeamID     string            `json:"team_id"`
			Kind       string            `json:"kind"`
			Title      string            `json:"title"`
			Content    string            `json:"content"`
			Locked     bool              `json:"locked"`
			Provenance memory.Provenance `json:"provenance"`
		}
		if err := c.Bind().Body(&dto); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}

		// Entries from before stay readable. New ones belong in the pages with
		// versions, which are what agents get.
		if strings.TrimSpace(dto.Kind) == memory.KindPlaybook {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "use_playbook_pages",
				"message": "playbooks are pages now: PUT " + APIPrefix + "/workspaces/:ws/playbooks/page or /factories/:id/playbooks/page"})
		}

		isHuman := p.Kind == auth.KindHuman
		scopeKind := strings.TrimSpace(dto.ScopeKind)
		scopeID := strings.TrimSpace(dto.ScopeID)
		if !isHuman {
			// P0-2: Agents can only write to their own personal agent scope and cannot lock/user-save.
			if scopeKind != memory.ScopeAgent || scopeID != p.ID {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_scope_denied"})
			}
		}

		if scopeKind == memory.ScopeUser {
			if scopeID != "" && scopeID != p.ID {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "not_your_memory"})
			}
			scopeID = p.ID
		}

		entry := memory.MemoryEntry{
			WorkspaceID: ws,
			ScopeKind:   scopeKind,
			ScopeID:     scopeID,
			TeamID:      strings.TrimSpace(dto.TeamID),
			Kind:        strings.TrimSpace(dto.Kind),
			Title:       dto.Title,
			Content:     dto.Content,
			Locked:      isHuman && dto.Locked,
			UserSaved:   isHuman,
			Archived:    false,
			Provenance:  dto.Provenance,
			CreatedBy:   p.ID,
		}
		if entry.ScopeKind == "" {
			entry.ScopeKind = memory.ScopeWorkspace
		}
		if entry.Shared() && authz.HasAdminFlag(p) {
			entry.ApprovedBy = p.ID
		}
		if entry.Provenance.ActorID == "" || !isHuman {
			entry.Provenance.ActorID = p.ID
		}

		saved, err := store.CreateEntry(c.Context(), entry)
		if err != nil {
			if errors.Is(err, memory.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			log.Printf("memory: create failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		emitAudit(c, ws, p.ID, "memory.entry.create", saved.ID+":"+saved.ScopeKind+":"+saved.ScopeID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"memory": saved})
	})

	api.Patch("/workspaces/:ws/memories/:id", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var body struct {
			memory.PatchEntryInput
			Approved *bool `json:"approved"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		isHuman := p.Kind == auth.KindHuman
		if !isHuman && body.Locked != nil {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_change_lock"})
		}
		existing, err := store.GetEntry(c.Context(), ws, c.Params("id"))
		if errors.Is(err, memory.ErrNotFound) || (err == nil && existing.ScopeKind == memory.ScopeUser && existing.ScopeID != personOf(p)) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "memory_not_found"})
		} else if err != nil {
			log.Printf("memory: read failed ws=%s id=%s: %v", ws, c.Params("id"), err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		if !isHuman {
			if existing.ScopeKind != memory.ScopeAgent || existing.ScopeID != p.ID {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_scope_denied"})
			}
		}

		// What an admin approved, only an admin changes.
		if admin := isHuman && authz.HasAdminFlag(p); !admin && (body.Approved != nil || existing.ApprovedBy != "") {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		if body.Approved != nil {
			if !existing.Shared() {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "only_shared_memory_is_approved"})
			}
			by := ""
			if *body.Approved {
				by = p.ID
			}
			body.ApprovedBy = &by
		}

		saved, err := store.PatchEntry(c.Context(), ws, c.Params("id"), body.PatchEntryInput, isHuman)
		if err != nil {
			switch {
			case errors.Is(err, memory.ErrNotFound):
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "memory_not_found"})
			case errors.Is(err, memory.ErrLockedImmutable):
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "memory_locked"})
			case errors.Is(err, memory.ErrInvalidInput):
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			default:
				log.Printf("memory: patch failed ws=%s id=%s: %v", ws, c.Params("id"), err)
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
			}
		}
		action := "memory.entry.patch"
		if body.Approved != nil && *body.Approved {
			action = "memory.entry.approve"
		}
		emitAudit(c, ws, p.ID, action, saved.ID)
		return c.JSON(fiber.Map{"memory": saved})
	})

	api.Post("/workspaces/:ws/memories/hydrate", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var req memory.HydrateRequest
		if len(strings.TrimSpace(string(c.Body()))) > 0 {
			if err := c.Bind().Body(&req); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
			}
		}
		req.WorkspaceID, req.UserID = ws, personOf(p)
		entries, err := store.ListForHydration(c.Context(), ws, req.FactoryID, req.AgentID, req.UserID)
		if err != nil {
			log.Printf("memory: hydrate query failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		bindings, err := store.ListBindings(c.Context(), ws)
		if err != nil {
			log.Printf("memory: bindings query failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		resolved := memory.ResolveBinding(bindings, ws, req.FactoryID, req.AgentID)
		res := memory.BuildPreRunMemoryBlock(readable(p, entries), resolved, req)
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
		if len(strings.TrimSpace(string(c.Body()))) > 0 {
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
			}
		}
		scopeKind := strings.TrimSpace(body.ScopeKind)
		scopeID := strings.TrimSpace(body.ScopeID)
		// P0-2: Agents may only curate their own personal agent scope.
		if p.Kind != auth.KindHuman {
			if scopeKind != memory.ScopeAgent || scopeID != p.ID {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_curate_scope_denied"})
			}
		}
		if scopeKind == memory.ScopeUser {
			scopeID = p.ID
		}
		if body.MaxActive <= 0 {
			body.MaxActive = 50
		}
		res, err := memory.RunLRUCuration(c.Context(), store, ws, scopeKind, scopeID, body.MaxActive)
		if err != nil {
			log.Printf("memory: curate failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		emitAudit(c, ws, p.ID, "memory.lru.curate", ws+":"+scopeKind+":"+strconv.Itoa(res.ArchivedCount))
		return c.JSON(res)
	})

	api.Get("/workspaces/:ws/memory-bindings", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := store.ListBindings(c.Context(), ws)
		if err != nil {
			log.Printf("memory: list bindings failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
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
		var dto struct {
			TargetKind  string         `json:"target_kind"`
			TargetID    string         `json:"target_id"`
			ProviderKey string         `json:"provider_key"`
			Config      map[string]any `json:"config"`
			AutoHydrate bool           `json:"auto_hydrate"`
			AutoCapture bool           `json:"auto_capture"`
		}
		if err := c.Bind().Body(&dto); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		saved, err := store.UpsertBinding(c.Context(), memory.MemoryBinding{
			WorkspaceID: ws,
			TargetKind:  dto.TargetKind,
			TargetID:    dto.TargetID,
			ProviderKey: dto.ProviderKey,
			Config:      dto.Config,
			AutoHydrate: dto.AutoHydrate,
			AutoCapture: dto.AutoCapture,
			UpdatedBy:   p.ID,
		})
		if err != nil {
			if errors.Is(err, memory.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			log.Printf("memory: upsert binding failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		emitAudit(c, ws, p.ID, "memory.binding.upsert", saved.TargetKind+":"+saved.TargetID+"->"+saved.ProviderKey)
		return c.JSON(fiber.Map{"binding": saved})
	})
}
