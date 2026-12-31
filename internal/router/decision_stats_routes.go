package router

import (
	"regexp"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/decision"
	"github.com/gofiber/fiber/v3"
)

var decisionStatsEvaluatorFilterRe = regexp.MustCompile(`^[a-z0-9_.-]+$`)

// registerDecisionStatsRoute mounts GET /api/v1/system/decision-stats (admin-only),
// returning live lock-free telemetry from the Gateway's Google Gemini Decision 2 client.
// Every response is marked no-store; ?evaluator=<name> narrows by_evaluator to one evaluator.
func registerDecisionStatsRoute(api fiber.Router, cli *decision.Client) {
	if api == nil {
		return
	}
	noStore := func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.Next()
	}
	api.Get("/system/decision-stats", noStore, authz.RequireAdminFlag, func(c fiber.Ctx) error {
		filter := strings.ToLower(strings.TrimSpace(c.Query("evaluator")))
		if filter != "" && (len(filter) > 64 || !decisionStatsEvaluatorFilterRe.MatchString(filter)) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid evaluator filter"})
		}
		snap := cli.SnapshotStats()
		byEvaluator := make([]decision.EvaluatorStats, 0, len(snap.ByEvaluator))
		for _, ev := range snap.ByEvaluator {
			if filter == "" || ev.Evaluator == filter {
				byEvaluator = append(byEvaluator, ev)
			}
		}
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
			"by_evaluator":      byEvaluator,
			"gathered_at":       time.Now().UTC().Format(time.RFC3339Nano),
		})
	})
}
