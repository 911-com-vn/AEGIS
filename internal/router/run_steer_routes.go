package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
)

// SteerPublisher publishes live mid-turn steering instructions to a running
// ACP session over NATS (F17-Δ4 #6).
type SteerPublisher interface {
	PublishSteer(ctx context.Context, workspaceID, runID string, payload []byte) error
}

// SteerSubjectFor builds the canonical NATS subject for mid-turn steering.
func SteerSubjectFor(workspaceID, runID string) string {
	return fmt.Sprintf("aegis.v1.%s.run.%s.steer", workspaceID, runID)
}

// RegisterRunSteerRoutes mounts POST /api/v1/runs/:id/steer so operators can
// steer an active ACP run mid-turn via `_session/steering` without cancelling.
func RegisterRunSteerRoutes(api fiber.Router, runs cluster.RunStore, pub SteerPublisher) {
	if api == nil {
		return
	}

	api.Post("/runs/:id/steer", func(c fiber.Ctx) error {
		runID := strings.TrimSpace(c.Params("id"))
		var body struct {
			Text string `json:"text"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		text := strings.TrimSpace(body.Text)
		if text == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "text is required"})
		}
		if !canAccessRun(c, runs, runID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "run_not_found"})
		}
		wsID, lane := defaultWorkspaceID, ""
		if runs != nil {
			rec, ok := runs.Record(runID)
			if !ok {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "run_not_found"})
			}
			lane = rec.Lane
			if rec.WorkspaceID != "" {
				wsID = rec.WorkspaceID
			}
		}
		p, _ := auth.PrincipalFrom(c)
		if pub == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "steer publisher not configured"})
		}
		payload, err := json.Marshal(map[string]any{
			"run_id":       runID,
			"workspace_id": wsID,
			"text":         text,
			"principal_id": p.ID,
			"ts":           time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "marshal failed"})
		}
		if err := pub.PublishSteer(c.Context(), wsID, runID, payload); err != nil {
			return c.Status(http.StatusBadGateway).JSON(fiber.Map{"error": "steer publish failed"})
		}
		metrics.Default.IncIntervention(wsID, lane, "steer")
		return c.Status(http.StatusAccepted).JSON(fiber.Map{
			"run_id":    runID,
			"delivered": true,
			"subject":   SteerSubjectFor(wsID, runID),
		})
	})
}
