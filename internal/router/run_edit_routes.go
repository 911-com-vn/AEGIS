package router

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

// RegisterPendingRunEditRoute mounts PATCH /api/v1/runs/:id/prompt (AG-16) so
// callers can edit a queued run's prompt before dispatch starts, with audit trail.
func RegisterPendingRunEditRoute(api fiber.Router, runs cluster.RunStore, prompts *queue.PendingPromptStore, ledger audit.Ledger) {
	if api == nil || runs == nil || prompts == nil {
		return
	}
	api.Patch("/runs/:id/prompt", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		runID := strings.Clone(strings.TrimSpace(c.Params("id")))
		rec, exists := runs.Record(runID)
		if !exists || !principalCanAccess(p, rec.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "run_not_found"})
		}
		c.Locals("audit.workspace_id", rec.WorkspaceID)
		if rec.Status != cluster.RunQueued {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "run_already_started"})
		}
		var body struct {
			Prompt string `json:"prompt"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Prompt) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "prompt_required"})
		}
		if len(body.Prompt) > 128<<10 {
			return c.Status(http.StatusRequestEntityTooLarge).JSON(fiber.Map{"error": "prompt_too_large"})
		}
		_, err := prompts.Edit(runID, rec.WorkspaceID, body.Prompt)
		if errors.Is(err, queue.ErrRunAlreadyStarted) {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "run_already_started"})
		}
		if errors.Is(err, queue.ErrPendingRunNotFound) {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "run_not_editable"})
		}
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: rec.WorkspaceID,
				TaskID:      rec.TaskID,
				RunID:       runID,
				PrincipalID: p.ID,
				Action:      "run.prompt.edited",
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{"run_id": runID, "status": "updated"})
	})
}
