package router

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/memory"
	"github.com/gofiber/fiber/v3"
)

// RegisterMemorySessionRoutes mounts Wave Mem-2 endpoints under /api/v1:
//   - GET /workspaces/:ws/task-sessions
//   - POST /workspaces/:ws/task-sessions/upsert
//   - POST /workspaces/:ws/task-sessions/:id/rotate
//   - POST /workspaces/:ws/task-sessions/context-delta
func RegisterMemorySessionRoutes(api fiber.Router, store memory.SessionStore, ledger audit.Ledger) {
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

	api.Get("/workspaces/:ws/task-sessions", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		items, err := store.ListSessions(c.Context(), ws)
		if err != nil {
			log.Printf("memory: list sessions failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		return c.JSON(fiber.Map{"workspace_id": ws, "sessions": items})
	})

	api.Post("/workspaces/:ws/task-sessions/upsert", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		// P0-1: Dedicated upsert DTO — never bind ID, CreatedAt, UpdatedAt, RotatedAt.
		var dto struct {
			AgentID               string               `json:"agent_id"`
			AdapterType           string               `json:"adapter_type"`
			TaskKey               string               `json:"task_key"`
			SessionDisplayID      string               `json:"session_display_id"`
			LastRunID             string               `json:"last_run_id"`
			RunCount              int                  `json:"run_count"`
			CumulativeInputTokens int64                `json:"cumulative_input_tokens"`
			ContextHashes         memory.ContextHashes `json:"context_hashes"`
		}
		if err := c.Bind().Body(&dto); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		// P0-3: Agents may only upsert their own task sessions.
		if p.Kind == auth.KindAgent && strings.TrimSpace(dto.AgentID) != p.ID {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_session_owner_mismatch"})
		}
		saved, err := store.UpsertSession(c.Context(), memory.AgentTaskSession{
			WorkspaceID:           ws,
			AgentID:               dto.AgentID,
			AdapterType:           dto.AdapterType,
			TaskKey:               dto.TaskKey,
			SessionDisplayID:      dto.SessionDisplayID,
			LastRunID:             dto.LastRunID,
			RunCount:              dto.RunCount,
			CumulativeInputTokens: dto.CumulativeInputTokens,
			ContextHashes:         dto.ContextHashes,
		})
		if err != nil {
			if errors.Is(err, memory.ErrInvalidInput) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			log.Printf("memory: upsert session failed ws=%s: %v", ws, err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		return c.JSON(fiber.Map{"session": saved})
	})

	api.Post("/workspaces/:ws/task-sessions/:id/rotate", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		// P0-3: Agents may only rotate their own sessions.
		if p.Kind == auth.KindAgent {
			existing, err := store.GetSession(c.Context(), ws, c.Params("id"))
			if err != nil {
				if errors.Is(err, memory.ErrNotFound) {
					return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "session_not_found"})
				}
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
			}
			if existing.AgentID != p.ID {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_session_owner_mismatch"})
			}
		}
		rotated, err := store.RotateSession(c.Context(), ws, c.Params("id"))
		if err != nil {
			if errors.Is(err, memory.ErrNotFound) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "session_not_found"})
			}
			log.Printf("memory: rotate session failed ws=%s id=%s: %v", ws, c.Params("id"), err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: ws,
				PrincipalID: p.ID,
				Action:      "memory.session.rotate",
				Command:     rotated.ID + ":" + rotated.AdapterType + ":" + rotated.TaskKey,
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{"session": rotated})
	})

	api.Post("/workspaces/:ws/task-sessions/context-delta", func(c fiber.Ctx) error {
		_, _, ok := requireWs(c)
		if !ok {
			return nil
		}
		var body struct {
			PrevHashes  memory.ContextHashes  `json:"prev_hashes"`
			Description string                `json:"description"`
			Comments    []memory.CommentBlock `json:"comments"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		return c.JSON(memory.ComputeContextDelta(body.PrevHashes, body.Description, body.Comments))
	})
}
