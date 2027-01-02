package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/observability"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerObservabilityAlerts wires the WS1 Root-Cause Attribution correlator,
// persistent system_incidents store, proactive Telegram/Slack/Webhook alert
// dispatcher, and /api/v1/incidents operator endpoints (Issue #217).
func registerObservabilityAlerts(
	ctx context.Context,
	pgPool *pgxpool.Pool,
	api fiber.Router,
	reg *cluster.Registry,
	sp *selfProtection,
	autoStore automation.AutomationStore,
	runStore cluster.RunStore,
) {
	var store observability.IncidentStore
	if pgPool != nil {
		store = observability.NewPGStore(pgPool)
	} else {
		store = observability.NewMemoryStore()
	}

	provider := func(c context.Context) ([]cluster.AnomalyItem, []cluster.NodeStatus, []cluster.RunRecord) {
		now := time.Now().UTC()
		in := cluster.AnomalyInputs{}
		if sp != nil && sp.quotaBreaker != nil {
			in.QuotaBreakers = sp.quotaBreaker.Snapshot(c, now)
		}
		if sp != nil && sp.burnRate != nil {
			for _, b := range sp.burnRate.HighUtilization(c, 0.80, now) {
				in.BurnRates = append(in.BurnRates, cluster.BurnRateSummary{
					Scope:       b.Scope,
					WorkspaceID: b.WorkspaceID,
					CurrentRuns: b.CurrentRuns,
					LimitRuns:   b.LimitRuns,
					Utilization: b.Utilization,
				})
			}
		}
		if ss, ok := autoStore.(automation.SafetyStore); ok && ss != nil {
			if paused, err := ss.ListAutoPaused(c); err == nil {
				for _, a := range paused {
					in.AutoPaused = append(in.AutoPaused, cluster.AutoPausedAutomationSummary{
						ID:                  a.ID,
						WorkspaceID:         a.WorkspaceID,
						ConsecutiveFailures: a.ConsecutiveFailures,
						Reason:              a.AutoPausedReason,
						PausedAt:            a.AutoPausedAt,
					})
				}
			}
		}
		var nodes []cluster.NodeStatus
		if reg != nil {
			nodes = reg.Online()
			in.Nodes = nodes
			in.ReapedContainerCount = func(n cluster.NodeStatus) int64 { return n.ReapedContainersTotal }
		}
		var recentRuns []cluster.RunRecord
		if runStore != nil {
			if recs, err := runStore.ListAll(); err == nil {
				cutoff := now.Add(-time.Hour)
				for _, r := range recs {
					if !r.UpdatedAt.Before(cutoff) {
						recentRuns = append(recentRuns, r)
						if r.Status == cluster.RunOrphaned {
							in.RecentOrphanedRuns++
						}
					}
				}
			}
		}
		rep := cluster.EvaluateAnomalies(in, now)
		return rep.Items, nodes, recentRuns
	}

	cfg := observability.AlertConfigFromEnv()
	disp := observability.NewDispatcher(cfg, store, provider, nil)
	go disp.Run(ctx)
	if cfg.HasChannels() {
		log.Printf("gatewayd: observability RCA alert dispatcher enabled (interval=%s, cooldown=%s, telegram=%v, slack=%v, webhook=%v)",
			cfg.Interval, cfg.Cooldown, cfg.TelegramBotToken != "" && cfg.TelegramChatID != "", cfg.SlackWebhookURL != "", cfg.WebhookURL != "")
	} else {
		log.Printf("gatewayd: observability RCA correlator active (interval=%s; set AEGIS_ALERT_TELEGRAM_* or AEGIS_ALERT_SLACK_WEBHOOK_URL for push alerts)", cfg.Interval)
	}

	if api == nil {
		return
	}
	api.Get("/incidents", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit"))
		items, err := store.List(c.Context(), observability.ListFilter{
			Status:         c.Query("status"),
			Severity:       c.Query("severity"),
			RootCauseLayer: c.Query("root_cause_layer"),
			NodeID:         c.Query("node_id"),
			Limit:          limit,
		})
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "failed to list incidents"})
		}
		return c.JSON(fiber.Map{"items": items, "count": len(items)})
	})
	api.Get("/incidents/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		rec, err := store.Get(c.Context(), c.Params("id"))
		if errors.Is(err, observability.ErrIncidentNotFound) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "incident_not_found"})
		}
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "failed to load incident"})
		}
		return c.JSON(rec)
	})
	api.Post("/incidents/:id/ack", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if err := store.Ack(c.Context(), c.Params("id")); errors.Is(err, observability.ErrIncidentNotFound) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "incident_not_found"})
		} else if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "failed to ack incident"})
		}
		return c.JSON(fiber.Map{"status": "acked"})
	})
	api.Post("/incidents/:id/resolve", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if err := store.Resolve(c.Context(), c.Params("id"), time.Now().UTC()); errors.Is(err, observability.ErrIncidentNotFound) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "incident_not_found"})
		} else if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "failed to resolve incident"})
		}
		return c.JSON(fiber.Map{"status": "resolved"})
	})
}
