package router

import (
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/decision"
	"github.com/gofiber/fiber/v3"
)

// registerDecisionStatsRoute mounts GET /api/v1/system/decision-stats (admin-only),
// returning live lock-free telemetry from the Gateway's Google Gemini Decision 2 client.
func registerDecisionStatsRoute(api fiber.Router, cli *decision.Client) {
	if api == nil {
		return
	}
	api.Get("/system/decision-stats", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		snap := cli.SnapshotStats()
		return c.JSON(fiber.Map{
			"enabled":           snap.Enabled,
			"provider":          snap.Provider,
			"model":             snap.Model,
			"requests":          snap.Requests,
			"succeeded":         snap.Succeeded,
			"fallbacks":         snap.Fallbacks,
			"sovereign_blocked": snap.SovereignBlocked,
			"input_tokens":      snap.InputTokens,
			"total_ms":          snap.TotalMS,
			"avg_latency_ms":    snap.AvgLatencyMS,
			"estimated_usd":     snap.EstimatedUSD,
			"by_evaluator":      snap.ByEvaluator,
			"gathered_at":       time.Now().UTC().Format(time.RFC3339Nano),
		})
	})
}
