// Package router - F19 Factory integration/automation read + manual fire
// endpoints (spec §6.2-§6.4). Mounted behind bearer + audit + workspace scope.
// F15/F16 MCP handlers remain owned by those lanes; no duplicates here.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

// FactoryAutomationStore is the F19 automation read surface.
type FactoryAutomationStore interface {
	ListByFactory(ctx context.Context, factoryID string) ([]automation.FactoryAutomation, error)
	GetAutomation(ctx context.Context, automationID string) (automation.FactoryAutomation, error)
}

// FactoryIntegrationDeps wires the F19 factory-scoped endpoints.
type FactoryIntegrationDeps struct {
	FactoryStore  FactoryStore
	Automations   FactoryAutomationStore
	Deliveries    integration.DeliveryStore
	Registry      *integration.Registry
	Secrets       *integration.SecretResolver
	Creator       integration.WorkItemCreator
	Admission     *integration.Admission
	FireLimiter   *integration.FireLimiter
	Ledger        audit.Ledger
	PublicBaseURL string
	Now           func() time.Time
}

// RegisterFactoryIntegrationRoutes mounts:
//
//	GET  /api/v1/factories/:id/automations
//	GET  /api/v1/factories/:id/integrations
//	GET  /api/v1/factories/:id/integrations/deliveries
//	POST /api/v1/factories/:id/automations/:automation_id/fire
func RegisterFactoryIntegrationRoutes(g fiber.Router, ledger audit.Ledger, deps FactoryIntegrationDeps) {
	if g == nil || deps.FactoryStore == nil {
		return
	}
	if deps.Secrets == nil {
		deps.Secrets = integration.NewSecretResolver("", "")
	}
	if deps.Ledger == nil {
		deps.Ledger = ledger
	}
	if deps.FireLimiter == nil {
		deps.FireLimiter = integration.NewFireLimiterFromEnv()
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	h := factoryHandler

	g.Get("/factories/:id/automations", h(func(c fiber.Ctx) error { return f19ListAutomations(c, deps) }))
	g.Get("/factories/:id/integrations", h(func(c fiber.Ctx) error { return f19ListIntegrations(c, deps) }))
	g.Get("/factories/:id/integrations/deliveries", h(func(c fiber.Ctx) error { return f19ListDeliveries(c, deps) }))
	g.Post("/factories/:id/automations/:automation_id/fire", h(func(c fiber.Ctx) error { return f19FireAutomation(c, deps) }))
	g.Post("/factories/:id/automations/:automation_id/publish", h(func(c fiber.Ctx) error { return f19PublishAutomation(c, deps) }))
}

func f19ListAutomations(c fiber.Ctx, deps FactoryIntegrationDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, deps.FactoryStore, c.Params("id"), p)
	if err != nil {
		return err
	}
	if deps.Automations == nil {
		return factoryErr(c, http.StatusServiceUnavailable, "automation_store_unavailable")
	}
	rows, err := deps.Automations.ListByFactory(c.Context(), f.ID)
	if err != nil {
		return factoryErr(c, http.StatusInternalServerError, "automation_store_error")
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].CreatedAt.Before(rows[j].CreatedAt)
	})
	if raw := c.Query("enabled"); raw != "" {
		if b, perr := strconv.ParseBool(raw); perr == nil {
			filtered := rows[:0]
			for _, r := range rows {
				if r.Enabled == b {
					filtered = append(filtered, r)
				}
			}
			rows = filtered
		}
	}
	if kind := c.Query("trigger_kind"); kind != "" {
		filtered := rows[:0]
		for _, r := range rows {
			if integration.JSONString(r.TriggerSpec, "trigger_kind") == kind || f19AutomationTriggerKind(r) == kind {
				filtered = append(filtered, r)
			}
		}
		rows = filtered
	}
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	cursor := 0
	if raw := c.Query("cursor"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n > 0 {
			cursor = n
		}
	}
	if cursor > len(rows) {
		cursor = len(rows)
	}
	end := cursor + limit
	if end > len(rows) {
		end = len(rows)
	}
	items := make([]fiber.Map, 0, end-cursor)
	now := deps.Now().UTC()
	for _, r := range rows[cursor:end] {
		d := fiber.Map{
			"automation_id":          r.ID,
			"name":                   r.Name,
			"display_name":           r.DisplayName,
			"trigger_index":          r.TriggerIndex,
			"enabled":                r.Enabled,
			"trigger_kind":           f19AutomationTriggerKind(r),
			"trigger_spec":           r.TriggerSpec,
			"target_worker":          r.TargetWorker,
			"target_stage":           r.TargetStage,
			"target_overrides":       r.TargetOverrides,
			"definition_snapshot_id": r.DefinitionSnapshotID,
			"last_run_id":            r.LastRunID,
			"last_status":            r.LastStatus,
			"last_fired_at":          r.LastFiredAt,
			"next_due_at":            nil,
			"skip_reason":            r.SkipReason,
			"is_test":                r.IsTest,
			"paused_connection":      r.PausedConnection,
		}
		if f19AutomationTriggerKind(r) == "cron" {
			d["timezone"] = automation.CronTimezone(r.TriggerSpec)
			if due, derr := automation.NextDueAt(r.TriggerSpec, now); derr == nil && due != nil {
				d["next_due_at"] = due.UTC()
			}
		}
		items = append(items, d)
	}
	resp := fiber.Map{"items": items}
	if end < len(rows) {
		resp["next_cursor"] = strconv.Itoa(end)
	}
	return c.JSON(resp)
}

func f19AutomationTriggerKind(r automation.FactoryAutomation) string {
	if kind, ok := r.TriggerSpec["trigger_kind"].(string); ok && kind != "" {
		return kind
	}
	return integration.TriggerKindFromSpec(integration.JSONString(r.TriggerSpec, "provider"), integration.JSONString(r.TriggerSpec, "event"))
}

var plannedProviders = []string{"gitlab", "teams", "jira", "azure_devops"}

func f19ListIntegrations(c fiber.Ctx, deps FactoryIntegrationDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, deps.FactoryStore, c.Params("id"), p)
	if err != nil {
		return err
	}
	var tree *definition.Tree
	if f.DefinitionID != "" {
		if snap, serr := deps.FactoryStore.Snapshot(c.Context(), f.DefinitionID); serr == nil {
			tree, _ = definition.Parse(snap.Files)
		}
	}
	declared := map[string]bool{}
	if tree != nil {
		for _, in := range tree.Factory.Integrations {
			declared[strings.ToLower(in.Type)] = true
		}
		for _, cf := range tree.Factory.CodeForges {
			detected := integration.DetectForgeProvider(cf)
			if detected != "unknown" {
				declared[detected] = true
			}
			declared[strings.ToLower(cf)] = true
		}
	}
	items := []fiber.Map{}
	for _, provider := range []string{"github", "linear", "slack"} {
		secret := deps.Secrets.Resolve(f.WorkspaceID, provider, "")
		items = append(items, f19IntegrationDTO(c, deps, f.ID, f.WorkspaceID, provider,
			declared[provider], secret.Configured, "available"))
	}
	for _, provider := range plannedProviders {
		items = append(items, f19IntegrationDTO(c, deps, f.ID, f.WorkspaceID, provider,
			false, false, "planned"))
	}
	customs := []fiber.Map{}
	if tree != nil {
		names := make([]string, 0, len(tree.Webhooks))
		for name := range tree.Webhooks {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			w := tree.Webhooks[name]
			enabled := w.Enabled == nil || *w.Enabled
			secretName := w.SecretName
			cfg := deps.Secrets.Resolve(f.WorkspaceID, name, secretName)
			scheme := w.SignatureScheme
			if w.AuthMode == "token" || w.AuthMode == "" {
				scheme = integration.SchemeToken
			} else if w.AuthMode == "url-token" {
				scheme = integration.SchemeURLToken
			}
			customs = append(customs, fiber.Map{
				"name": name, "auth_mode": w.AuthMode, "signature_scheme": scheme,
				"enabled": enabled, "secret_configured": cfg.Configured,
				"webhook_path": "/api/v1/webhooks/" + name,
			})
			items = append(items, f19IntegrationDTO(c, deps, f.ID, f.WorkspaceID, name,
				true, cfg.Configured, "custom"))
		}
	}
	// Attach custom_webhooks to every item (contract §6.3 shape).
	for _, item := range items {
		item["custom_webhooks"] = customs
	}
	return c.JSON(fiber.Map{"items": items})
}

func f19IntegrationDTO(c fiber.Ctx, deps FactoryIntegrationDeps, factoryID, workspaceID, provider string, configured, secretConfigured bool, status string) fiber.Map {
	path := "/api/v1/webhooks/" + provider
	d := fiber.Map{
		"provider":            provider,
		"configured":          configured,
		"status":              status,
		"secret_configured":   secretConfigured,
		"webhook_path":        path,
		"events":              []string{},
		"enabled_automations": 0,
		"last_delivery":       nil,
	}
	if deps.PublicBaseURL != "" {
		d["webhook_url"] = strings.TrimRight(deps.PublicBaseURL, "/") + path
	}
	if deps.Automations != nil {
		if rows, err := deps.Automations.ListByFactory(c.Context(), factoryID); err == nil {
			n := 0
			for _, r := range rows {
				if r.Enabled && integration.JSONString(r.TriggerSpec, "provider") == provider {
					n++
					d["events"] = append(d["events"].([]string), integration.JSONString(r.TriggerSpec, "event"))
				}
			}
			d["enabled_automations"] = n
		}
	}
	if deps.Deliveries != nil {
		if rows, err := deps.Deliveries.List(c.Context(), factoryID, provider, "", time.Time{}, 1); err == nil && len(rows) > 0 {
			last := rows[0]
			d["last_delivery"] = fiber.Map{
				"delivery_id": last.DeliveryID, "event_kind": last.EventKind,
				"signature_ok": last.SignatureOK, "received_at": last.ReceivedAt,
				"process_status": last.ProcessStatus,
			}
		}
	}
	_ = workspaceID
	return d
}

func f19ListDeliveries(c fiber.Ctx, deps FactoryIntegrationDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, deps.FactoryStore, c.Params("id"), p)
	if err != nil {
		return err
	}
	if deps.Deliveries == nil {
		return factoryErr(c, http.StatusServiceUnavailable, "delivery_store_unavailable")
	}
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	var since time.Time
	if raw := c.Query("since"); raw != "" {
		if t, perr := time.Parse(time.RFC3339, raw); perr == nil {
			since = t
		}
	}
	rows, err := deps.Deliveries.List(c.Context(), f.ID, c.Query("source"), c.Query("status"), since, limit)
	if err != nil {
		return factoryErr(c, http.StatusInternalServerError, "delivery_store_error")
	}
	admin := f20IsAdmin(p)
	includePayload := admin && c.Query("include_payload") == "true"
	items := make([]fiber.Map, 0, len(rows))
	for _, r := range rows {
		d := fiber.Map{
			"id": r.ID, "source": r.Source, "delivery_id": r.DeliveryID,
			"event_kind": r.EventKind, "signature_ok": r.SignatureOK,
			"received_at": r.ReceivedAt, "processed": r.Processed,
			"process_status": r.ProcessStatus, "work_item_id": r.WorkItemID,
			"work_item_ids": r.WorkItemIDs, "error": r.Error,
			"skip_reason": r.SkipReason, "is_test": r.IsTest,
		}
		if includePayload && len(r.Payload) > 0 {
			clean, _, rerr := integration.ScrubOutbound(string(r.Payload))
			if rerr == nil {
				clean = redact.ScrubProviderSecrets(clean)
				d["payload"] = json.RawMessage(clean)
			}
		}
		items = append(items, d)
	}
	return c.JSON(fiber.Map{"items": items})
}

func f19FireAutomation(c fiber.Ctx, deps FactoryIntegrationDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	if !f20IsAdmin(p) {
		if deps.Ledger != nil {
			_, _ = deps.Ledger.Append(c.Context(), audit.Event{
				PrincipalID: p.ID, Action: "automation.fire", Outcome: "denied", TaskID: "auto:" + c.Params("automation_id"),
			})
		}
		return factoryErr(c, http.StatusForbidden, "automations.admin_required")
	}
	f, err := factoryLoad(c, deps.FactoryStore, c.Params("id"), p)
	if err != nil {
		return err
	}
	if deps.Automations == nil || deps.Deliveries == nil || deps.Creator == nil {
		return factoryErr(c, http.StatusServiceUnavailable, "fire_unavailable")
	}
	id := c.Params("automation_id")
	row, err := deps.Automations.GetAutomation(c.Context(), id)
	if err != nil || row.FactoryID != f.ID || row.WorkspaceID != f.WorkspaceID {
		return factoryErr(c, http.StatusNotFound, "automation_not_found")
	}
	if !row.Enabled {
		return factoryErr(c, http.StatusConflict, "automation_disabled")
	}
	var opts integration.FireOptions
	if len(c.Body()) > 0 {
		if err := json.Unmarshal(c.Body(), &opts); err != nil {
			return factoryErr(c, http.StatusBadRequest, "invalid_request")
		}
	}
	idemHeader := strings.TrimSpace(c.Get("Idempotency-Key"))
	if idemHeader != "" && strings.TrimSpace(opts.DeliveryKey) != "" && idemHeader != strings.TrimSpace(opts.DeliveryKey) {
		return factoryErr(c, http.StatusBadRequest, "invalid_request")
	}
	if idemHeader != "" && strings.TrimSpace(opts.DeliveryKey) == "" {
		opts.DeliveryKey = idemHeader
	}
	res, err := integration.ExecuteManualFire(c.Context(), integration.ManualFireInput{
		Automation:  toAutomationRow(row),
		WorkspaceID: f.WorkspaceID,
		FactoryID:   f.ID,
		PrincipalID: p.ID,
		Options:     opts,
		Store:       deps.Deliveries,
		Creator:     deps.Creator,
		Admission:   deps.Admission,
		Limiter:     deps.FireLimiter,
		Now:         deps.Now,
	})
	if err != nil {
		switch {
		case errors.Is(err, integration.ErrFireInvalidRequest):
			return factoryErr(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, integration.ErrFireRateLimited), errors.Is(err, integration.ErrFireQuotaExceeded):
			if deps.Ledger != nil {
				_, _ = deps.Ledger.Append(c.Context(), audit.Event{
					WorkspaceID: f.WorkspaceID, PrincipalID: p.ID,
					Action: "automation.fire", Outcome: "throttled", TaskID: "auto:" + id,
				})
			}
			return factoryErr(c, http.StatusTooManyRequests, err.Error())
		case strings.Contains(err.Error(), "admission"):
			return factoryErr(c, http.StatusTooManyRequests, "admission_throttled")
		case strings.Contains(err.Error(), "last_delivery"):
			return factoryErr(c, http.StatusUnprocessableEntity, err.Error())
		default:
			return factoryErr(c, http.StatusUnprocessableEntity, err.Error())
		}
	}
	if res.Fired > 0 && deps.Ledger != nil {
		action := "automation.fire"
		if res.IsTest {
			action = "automation.fire.test"
		}
		_, _ = deps.Ledger.Append(c.Context(), audit.Event{
			WorkspaceID: f.WorkspaceID, PrincipalID: p.ID,
			Action: action, Outcome: "ok", TaskID: "auto:" + id,
		})
	}
	return c.JSON(fiber.Map{
		"fired":              res.Fired,
		"work_item_ids":      res.WorkItemIDs,
		"mode":               res.Mode,
		"is_test":            res.IsTest,
		"reused_stages":      res.ReusedStages,
		"skip_reason":        res.SkipReason,
		"delivery_id":        res.DeliveryID,
		"used_last_delivery": res.UsedLast,
	})
}

// f19PublishAutomation is the explicit Publish gate for D19.12 imported/cloned
// (unpublished) automations. Admin-only; cannot be bypassed by an import.
func f19PublishAutomation(c fiber.Ctx, deps FactoryIntegrationDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	if !f20IsAdmin(p) {
		return factoryErr(c, http.StatusForbidden, "automations.admin_required")
	}
	f, err := factoryLoad(c, deps.FactoryStore, c.Params("id"), p)
	if err != nil {
		return err
	}
	if deps.Automations == nil {
		return factoryErr(c, http.StatusServiceUnavailable, "automation_store_unavailable")
	}
	store, ok := deps.Automations.(automation.UnpublishedMaterializeStore)
	if !ok {
		return factoryErr(c, http.StatusServiceUnavailable, "automation_publish_unavailable")
	}
	id := c.Params("automation_id")
	row, err := deps.Automations.GetAutomation(c.Context(), id)
	if err != nil || row.FactoryID != f.ID {
		return factoryErr(c, http.StatusNotFound, "automation_not_found")
	}
	if err := automation.PublishAutomation(c.Context(), store, id, p.ID); err != nil {
		return factoryErr(c, http.StatusInternalServerError, "automation_publish_failed")
	}
	if deps.Ledger != nil {
		_, _ = deps.Ledger.Append(c.Context(), audit.Event{
			WorkspaceID: f.WorkspaceID, PrincipalID: p.ID,
			Action: "automation.published", Outcome: "ok", TaskID: "auto:" + id,
		})
	}
	return c.JSON(fiber.Map{"published": true, "automation_id": id})
}

func toAutomationRow(a automation.FactoryAutomation) integration.AutomationRow {
	return integration.AutomationRow{
		AutomationID:         a.ID,
		FactoryID:            a.FactoryID,
		WorkspaceID:          a.WorkspaceID,
		Name:                 a.Name,
		Enabled:              a.Enabled,
		TriggerKind:          f19AutomationTriggerKind(a),
		TriggerSpec:          a.TriggerSpec,
		TargetWorker:         a.TargetWorker,
		TargetStage:          a.TargetStage,
		TargetOverrides:      a.TargetOverrides,
		DefinitionSnapshotID: a.DefinitionSnapshotID,
	}
}
