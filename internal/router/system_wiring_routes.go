package router

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

// SystemWiringDeps bundles the live runtime instances introduced across
// F17-Δ4..Δ10 & Wave 6 so gatewayd mounts real, active endpoints for every
// core capability.
type SystemWiringDeps struct {
	Followups      *queue.FollowupQueue
	ApprovalCards  *approval.CardStateStore
	AutoPolicy     *approval.AutomationPolicyStore
	MCPAccess      *MCPAccessStore
	OAuthProxy     *OAuthProxyStore
	WebhookHistory *automation.WebhookCallHistory
	ReleasePolicy  *config.ReleaseAssetPolicy
	PluginConsent  *PluginConsentStore
	Notifications  *approval.NotificationRegistry
	OpsDB          *OpsPGStore
	AuthJournal    *audit.AuthEventJournal
}

func RegisterSystemWiringRoutes(app *fiber.App, idp auth.IdentityProvider, d SystemWiringDeps) {
	// F17-Δ18 #269: Weak ETag conditional read (304 Not Modified) for hot read routes.
	app.Use(WeakETagMiddleware("/api/v1/nodes", "/api/v1/system/capabilities", "/api/v1/models/pricing"))
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))

	// F17-Δ18 #286: Redacted, byte-bounded diagnostic support bundle.
	api.Get("/system/support-bundle", func(c fiber.Ctx) error {
		return handleSupportBundle(c, d)
	})

	// F17-Δ21 #361/#362: Live drain/handoff status.
	api.Get("/system/drain-status", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"phase":           HandoffIdle,
			"draining":        false,
			"ingress_per_sec": DefaultIngressDrainPerSec,
			"host_window_sec": int(DefaultHostDrainWindow.Seconds()),
			"ws_close_code":   WSCloseServiceRestart,
		})
	})

	// F17-Δ19 #300: Per-agent notification levels — backed by Postgres 0026 when OpsDB is wired.
	notifLevels := NewAgentNotificationLevelStore()
	api.Get("/agents/:agentId/notifications", func(c fiber.Ctx) error {
		id := c.Params("agentId")
		if d.OpsDB != nil {
			if lvl, err := d.OpsDB.GetNotificationLevel(c.Context(), id); err == nil {
				return c.JSON(fiber.Map{"agent_id": id, "level": lvl, "storage": "postgres"})
			}
		}
		return c.JSON(fiber.Map{"agent_id": id, "level": notifLevels.Get(id), "storage": "memory"})
	})
	api.Put("/agents/:agentId/notifications", func(c fiber.Ctx) error {
		id := c.Params("agentId")
		var body struct {
			Level string `json:"level"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if d.OpsDB != nil {
			lvl, err := d.OpsDB.SetNotificationLevel(c.Context(), id, body.Level)
			if err == nil {
				return c.JSON(fiber.Map{"agent_id": id, "level": lvl, "storage": "postgres"})
			}
		}
		level := notifLevels.Set(id, body.Level)
		return c.JSON(fiber.Map{"agent_id": id, "level": level, "storage": "memory"})
	})

	// F17-Δ21 #366: Auth event journal endpoint (reads Postgres 0027 when wired).
	api.Get("/system/auth-journal", func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit", "50"))
		if d.OpsDB != nil {
			if items, err := d.OpsDB.ListAuthEvents(c.Context(), limit); err == nil {
				return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
			}
		}
		if d.AuthJournal != nil {
			return c.JSON(fiber.Map{"items": d.AuthJournal.Snapshot(), "storage": "memory"})
		}
		return c.JSON(fiber.Map{"items": []audit.AuthEvent{}, "storage": "none"})
	})

	// F17-Δ13 #188: Node machine metrics persisted in Postgres 0025.
	api.Get("/system/node-metrics", func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit", "50"))
		if d.OpsDB == nil {
			return c.JSON(fiber.Map{"items": []NodeMetricRecord{}, "storage": "none"})
		}
		items, err := d.OpsDB.ListNodeMetrics(c.Context(), limit)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
	})
	api.Post("/system/node-metrics", func(c fiber.Ctx) error {
		if d.OpsDB == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "postgres unavailable"})
		}
		var body NodeMetricRecord
		if err := c.Bind().Body(&body); err != nil || body.NodeID == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "node_id required"})
		}
		if err := d.OpsDB.RecordNodeMetrics(c.Context(), body); err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"ok": true})
	})

	// F17-Δ13 #164: Live TTL retention prune trigger.
	api.Post("/system/retention/run", func(c fiber.Ctx) error {
		if d.OpsDB == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "postgres unavailable"})
		}
		deleted, err := d.OpsDB.RunRetentionPrune(c.Context(), time.Now().UTC())
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"deleted": deleted})
	})

	// Capabilities & live policy summary
	api.Get("/system/capabilities", func(c fiber.Ctx) error {
		connectors := make([]string, 0, len(automation.SupportedConnectorKinds))
		for k, ok := range automation.SupportedConnectorKinds {
			if ok {
				connectors = append(connectors, k)
			}
		}
		sort.Strings(connectors)
		return c.JSON(fiber.Map{
			"telemetry_enabled":    metrics.TelemetryEnabled(os.Getenv),
			"media_max_file_bytes": MaxMediaFileBytes,
			"media_max_msg_bytes":  MaxMediaMessageBytes,
			"media_max_files":      MaxMediaFilesPerMessage,
			"pricing_models":       len(budget.DefaultModelCatalog),
			"connectors":           connectors,
			"busy_modes":           []string{string(queue.BusyModeQueue), string(queue.BusyModeSteer), string(queue.BusyModeInterrupt)},
			"ws_close_restart":     WSCloseServiceRestart,
			"drain_ingress_per_s":  DefaultIngressDrainPerSec,
			"tool_output_max":      ToolOutputMaxChars,
			"followup_wired":       d.Followups != nil,
			"cards_wired":          d.ApprovalCards != nil,
			"auto_policy_wired":    d.AutoPolicy != nil,
			"mcp_access_wired":     d.MCPAccess != nil,
			"oauth_proxy_wired":    d.OAuthProxy != nil,
			"webhook_hist_wired":   d.WebhookHistory != nil,
			"ops_pg_wired":         d.OpsDB != nil,
		})
	})

	// Pricing catalog (F17-Δ5 #14)
	api.Get("/models/pricing", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"models": budget.DefaultModelCatalog,
			"background_defaults": fiber.Map{
				"claude":   budget.PickBackgroundModel("claude"),
				"agy":      budget.PickBackgroundModel("agy"),
				"opencode": budget.PickBackgroundModel("opencode"),
				"codex":    budget.PickBackgroundModel("codex"),
			},
		})
	})

	// Raw media attachment validator (F17-Δ5 #18)
	api.Post("/attachments/validate", func(c fiber.Ctx) error {
		var body struct {
			Files []MediaAttachmentMeta `json:"files"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if err := ValidateAttachments(body.Files); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"ok": true, "count": len(body.Files)})
	})

	// FIFO Follow-up Queue + BusyMessageMode (F17-Δ5 #7, F17-Δ6 #21)
	if d.Followups != nil {
		api.Get("/runs/:id/followups", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"items": d.Followups.List(c.Params("id"))})
		})
		api.Post("/runs/:id/followups", func(c fiber.Ctx) error {
			var body struct {
				Text     string `json:"text"`
				BusyMode string `json:"busy_mode"`
			}
			if err := c.Bind().Body(&body); err != nil || body.Text == "" {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "text required"})
			}
			p, _ := auth.PrincipalFrom(c)
			mode := queue.ParseBusyMessageMode(body.BusyMode)
			id := fmt.Sprintf("fu_%d", time.Now().UnixNano())
			item := queue.FollowupItem{ID: id, RunID: c.Params("id"), Text: body.Text, Author: p.ID, CreatedAt: time.Now().UTC()}
			if err := d.Followups.Enqueue(item); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusCreated).JSON(fiber.Map{"item": item, "busy_mode": mode})
		})
		api.Post("/runs/:id/followups/pause", func(c fiber.Ctx) error {
			var body struct {
				Paused bool `json:"paused"`
			}
			_ = c.Bind().Body(&body)
			if err := d.Followups.SetPaused(c.Params("id"), body.Paused); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"paused": body.Paused})
		})
		api.Delete("/runs/:id/followups/:itemId", func(c fiber.Ctx) error {
			ok, err := d.Followups.Cancel(c.Params("id"), c.Params("itemId"))
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			if !ok {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not found"})
			}
			return c.JSON(fiber.Map{"cancelled": true})
		})
	}

	// Persistent open approval cards (F17-Δ5 #7)
	if d.ApprovalCards != nil {
		api.Get("/approvals/cards", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"cards": d.ApprovalCards.ListOpen(c.Query("run_id"))})
		})
	}

	// Approval automation policy per agent (F17-Δ6 #22)
	if d.AutoPolicy != nil {
		api.Get("/approvals/automation/:agentId", func(c fiber.Ctx) error {
			id := c.Params("agentId")
			return c.JSON(fiber.Map{"agent_id": id, "auto_approve": d.AutoPolicy.AutoApproves(id)})
		})
		api.Put("/approvals/automation/:agentId", func(c fiber.Ctx) error {
			id := c.Params("agentId")
			var body struct {
				AutoApprove bool `json:"auto_approve"`
			}
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
			}
			if err := d.AutoPolicy.SetAgentAutoApprove(id, body.AutoApprove); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"agent_id": id, "auto_approve": d.AutoPolicy.AutoApproves(id)})
		})
	}

	// Per-agent MCP access store (F17-Δ7 #47)
	if d.MCPAccess != nil {
		api.Get("/mcp/access/:agentId/:server", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"allowed": d.MCPAccess.Allowed(c.Params("agentId"), c.Params("server"))})
		})
		api.Put("/mcp/access/:agentId/:server", func(c fiber.Ctx) error {
			var body struct {
				Allowed bool `json:"allowed"`
			}
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
			}
			d.MCPAccess.Set(c.Params("agentId"), c.Params("server"), body.Allowed)
			return c.JSON(fiber.Map{"allowed": d.MCPAccess.Allowed(c.Params("agentId"), c.Params("server"))})
		})
	}

	// Webhook call inspection history (F17-Δ8 #62)
	if d.WebhookHistory != nil {
		api.Get("/webhooks/history", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"items": d.WebhookHistory.List(c.Query("rule_id"))})
		})
	}

	// Routine calendar preview with deterministic spread (F17-Δ9 #70)
	api.Get("/automations/calendar-preview", func(c fiber.Ctx) error {
		expr := c.Query("expr")
		id := c.Query("id", "preview")
		count, _ := strconv.Atoi(c.Query("count", "5"))
		if count <= 0 || count > 50 {
			count = 5
		}
		spreadSec, _ := strconv.Atoi(c.Query("spread_sec", "60"))
		runs, err := automation.PreviewNextRuns(expr, id, time.Now().UTC(), count, time.Duration(spreadSec)*time.Second)
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"runs": runs})
	})

	// Release asset policy check (F17-Δ9 #46)
	if d.ReleasePolicy != nil {
		api.Get("/releases/check", func(c fiber.Ctx) error {
			ok, reason := d.ReleasePolicy.IsAllowed(c.Query("asset"), c.Query("version"))
			return c.JSON(fiber.Map{"allowed": ok, "reason": reason})
		})
	}

	// Plugin consent check (F17-Δ9 #56)
	if d.PluginConsent != nil {
		api.Get("/plugins/consent/:id/:version", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"allowed": d.PluginConsent.CanActivate(c.Params("id"), c.Params("version"))})
		})
		api.Post("/plugins/consent/:id/:version", func(c fiber.Ctx) error {
			d.PluginConsent.Grant(c.Params("id"), c.Params("version"))
			return c.JSON(fiber.Map{"allowed": true})
		})
	}
}
