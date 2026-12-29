package router

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/identity"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func difyID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

// RegisterDifyEvalTraceHITLRoutes mounts live endpoints wiring:
//   - DF-20: 4-rubric reference-free Agent Judge (persists rubric_mode/criteria_scores in 0078)
//   - DF-21: Canonical trace deliveries (derived W3C IDs + uncertain retry fence in 0078)
//   - DF-23: Multi-channel HITL forms + pure-planner IM directory reconciliation (0078)
//   - DF-24: Deterministic blueprint condition normalizer
func RegisterDifyEvalTraceHITLRoutes(api fiber.Router, pool *pgxpool.Pool) {
	if api == nil {
		return
	}

	// ---- DF-20: 4-rubric Agent Judge ----
	api.Post("/eval/agent-4rubric/score", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "human_required"})
		}
		var body struct {
			ScorerResultID string   `json:"scorer_result_id"`
			RawOutput      string   `json:"raw_output"`
			Steps          []string `json:"steps"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.RawOutput) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "raw_output required"})
		}
		sanitizedSteps, truncated := eval.SanitizeTrajectorySteps(body.Steps)
		scored, err := eval.ValidateAgent4RubricOutput(body.RawOutput)
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		persisted := false
		if pool != nil && strings.TrimSpace(body.ScorerResultID) != "" {
			rawJSON, _ := json.Marshal(scored)
			wildcardWS := slices.Contains(p.Workspaces, "*")
			tag, err := pool.Exec(c.Context(), `
UPDATE scorer_results
SET rubric_mode = $2,
    criteria_scores = $3::jsonb,
    score = COALESCE($4, score)
WHERE id = $1
  AND ($5::boolean OR workspace_id = ANY($6::text[]))`,
				body.ScorerResultID, eval.RubricModeAgent4Rubric, rawJSON, scored.OverallScore, wildcardWS, p.Workspaces)
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			persisted = tag.RowsAffected() > 0
		}
		return c.JSON(fiber.Map{
			"rubric_mode":     eval.RubricModeAgent4Rubric,
			"score":           scored,
			"sanitized_steps": len(sanitizedSteps),
			"steps_truncated": truncated,
			"persisted":       persisted,
		})
	})

	// ---- DF-21: Canonical Trace Deliveries ----
	api.Post("/system/traces/deliveries", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			RootID   string `json:"root_id"`
			UnitKey  string `json:"unit_key"`
			Provider string `json:"provider"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.RootID) == "" || strings.TrimSpace(body.Provider) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "root_id and provider required"})
		}
		traceID := metrics.TraceIDFor(body.RootID)
		spanID := metrics.SpanIDFor(traceID, body.UnitKey)
		id := difyID("tdel")
		if pool != nil {
			if _, err := pool.Exec(c.Context(), `
INSERT INTO trace_deliveries (id, trace_id, provider, payload_rev, status)
VALUES ($1, $2, $3, 1, $4)`, id, traceID, body.Provider, string(metrics.DeliveryPending)); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"id":       id,
			"trace_id": traceID,
			"span_id":  spanID,
			"provider": body.Provider,
			"status":   metrics.DeliveryPending,
		})
	})

	api.Get("/system/traces/deliveries", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if pool == nil {
			return c.JSON(fiber.Map{"items": []map[string]any{}, "storage": "disabled"})
		}
		rows, err := pool.Query(c.Context(), `
SELECT id, trace_id, provider, payload_rev, status, lease_until, attempts, COALESCE(last_error, ''), created_at
FROM trace_deliveries
ORDER BY created_at DESC, id DESC
LIMIT 50`)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer rows.Close()
		out := make([]map[string]any, 0)
		for rows.Next() {
			var id, tid, prov, st, lastErr string
			var rev, att int
			var lease *time.Time
			var created time.Time
			if err := rows.Scan(&id, &tid, &prov, &rev, &st, &lease, &att, &lastErr, &created); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			out = append(out, map[string]any{
				"id": id, "trace_id": tid, "provider": prov, "payload_rev": rev,
				"status": st, "lease_until": lease, "attempts": att, "last_error": lastErr, "created_at": created,
			})
		}
		return c.JSON(fiber.Map{"items": out, "storage": "postgres"})
	})

	api.Post("/system/traces/deliveries/:id/mark-stale", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if pool == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "db_unavailable"})
		}
		var status string
		var lease *time.Time
		if err := pool.QueryRow(c.Context(), `SELECT status, lease_until FROM trace_deliveries WHERE id = $1`, c.Params("id")).Scan(&status, &lease); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		var lu time.Time
		if lease != nil {
			lu = *lease
		}
		next := metrics.MarkStaleExporting(metrics.DeliveryStatus(status), lu, time.Now().UTC())
		if string(next) != status {
			tag, err := pool.Exec(c.Context(), `UPDATE trace_deliveries SET status = $2, updated_at = NOW() WHERE id = $1 AND status = $3`,
				c.Params("id"), string(next), status)
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			if tag.RowsAffected() == 0 {
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "delivery_state_changed"})
			}
		}
		return c.JSON(fiber.Map{"id": c.Params("id"), "status": next})
	})

	api.Post("/system/traces/deliveries/:id/retry", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if pool == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "db_unavailable"})
		}
		var body struct {
			OperatorAckDuplicates bool `json:"operator_ack_duplicates"`
		}
		_ = c.Bind().Body(&body)
		var status string
		if err := pool.QueryRow(c.Context(), `SELECT status FROM trace_deliveries WHERE id = $1`, c.Params("id")).Scan(&status); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if err := metrics.CanRetryDelivery(metrics.DeliveryStatus(status), body.OperatorAckDuplicates); err != nil {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
		}
		tag, err := pool.Exec(c.Context(), `UPDATE trace_deliveries SET status = 'pending', attempts = attempts + 1, updated_at = NOW() WHERE id = $1 AND status = $2`,
			c.Params("id"), status)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if tag.RowsAffected() == 0 {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "delivery_state_changed"})
		}
		return c.JSON(fiber.Map{"id": c.Params("id"), "status": metrics.DeliveryPending})
	})

	// ---- DF-23: Multi-channel HITL forms ----
	api.Post("/hitl/forms", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			WorkspaceID string         `json:"workspace_id"`
			ApprovalID  string         `json:"approval_id"`
			Channel     string         `json:"channel"`
			Provider    string         `json:"provider"`
			FormSchema  map[string]any `json:"form_schema"`
			TTLSeconds  int            `json:"ttl_seconds"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		ws := strings.TrimSpace(body.WorkspaceID)
		if ws == "" || !p.HasWorkspaceAccess(ws) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "workspace_forbidden"})
		}
		c.Locals("audit.workspace_id", ws)
		ttl := 3600
		if body.TTLSeconds > 0 {
			ttl = body.TTLSeconds
		}
		form := approval.HITLForm{
			ID:          difyID("hform"),
			WorkspaceID: ws,
			ApprovalID:  strings.TrimSpace(body.ApprovalID),
			Channel:     approval.HITLChannel(body.Channel),
			Provider:    body.Provider,
			Schema:      body.FormSchema,
			Status:      "pending",
			ExpiresAt:   time.Now().UTC().Add(time.Duration(ttl) * time.Second),
		}
		if form.Provider == "" {
			form.Provider = string(form.Channel)
		}
		if err := form.Validate(); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		if pool != nil {
			if form.ApprovalID != "" {
				var exists bool
				if err := pool.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM approvals WHERE approval_id = $1 AND workspace_id = $2)`,
					form.ApprovalID, form.WorkspaceID).Scan(&exists); err != nil {
					return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
				}
				if !exists {
					return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "approval_not_found"})
				}
			}
			schemaBytes, _ := json.Marshal(form.Schema)
			if len(schemaBytes) == 0 {
				schemaBytes = []byte("{}")
			}
			var apr *string
			if form.ApprovalID != "" {
				apr = &form.ApprovalID
			}
			if _, err := pool.Exec(c.Context(), `
INSERT INTO human_input_forms (id, workspace_id, approval_id, channel, provider, form_schema, status, expires_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8)`,
				form.ID, form.WorkspaceID, apr, string(form.Channel), form.Provider, schemaBytes, form.Status, form.ExpiresAt); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"form": form})
	})

	api.Post("/hitl/forms/:id/submit", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if pool == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "db_unavailable"})
		}
		var body struct {
			ResponseData map[string]any `json:"response_data"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		var form approval.HITLForm
		var apr *string
		var ch string
		var exp *time.Time
		if err := pool.QueryRow(c.Context(), `
SELECT id, workspace_id, approval_id, channel, provider, status, expires_at
FROM human_input_forms WHERE id = $1`, c.Params("id")).Scan(
			&form.ID, &form.WorkspaceID, &apr, &ch, &form.Provider, &form.Status, &exp,
		); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if !p.HasWorkspaceAccess(form.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		c.Locals("audit.workspace_id", form.WorkspaceID)
		if apr != nil {
			form.ApprovalID = *apr
		}
		form.Channel = approval.HITLChannel(ch)
		if exp != nil {
			form.ExpiresAt = *exp
		}
		if err := form.SubmitResponse(string(p.Kind), body.ResponseData, time.Now().UTC()); err != nil {
			if errors.Is(err, approval.ErrHITLAgentForbidden) {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
		}
		respBytes, _ := json.Marshal(body.ResponseData)
		tag, err := pool.Exec(c.Context(), `
UPDATE human_input_forms SET status = $2, response_data = $3::jsonb, updated_at = NOW()
WHERE id = $1 AND status = 'pending'`,
			form.ID, form.Status, respBytes)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if tag.RowsAffected() == 0 {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "hitl_form_already_resolved"})
		}
		return c.JSON(fiber.Map{"form": form})
	})

	// ---- DF-23: Pure IM Directory Reconciliation Planner ----
	api.Post("/identity/directory/plan", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		var body struct {
			WorkspaceID string                     `json:"workspace_id"`
			Provider    string                     `json:"provider"`
			Entries     []identity.DirectoryEntry  `json:"entries"`
			Current     []identity.CurrentIdentity `json:"current"`
			Contacts    []identity.ContactRecord   `json:"contacts"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if body.WorkspaceID == "" || !principalCanAccess(p, body.WorkspaceID) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "workspace_forbidden"})
		}
		if body.Provider == "" {
			body.Provider = "slack"
		}
		plan := identity.PlanDirectorySync(body.Entries, body.Current, body.Contacts)
		status := "planned"
		if len(plan.Blocked) > 0 {
			status = "blocked"
		}
		runID := difyID("imsync")
		if pool != nil {
			summaryBytes, _ := json.Marshal(map[string]any{"actions": len(plan.Actions), "plan": plan.Actions})
			blockedBytes, _ := json.Marshal(plan.Blocked)
			if len(blockedBytes) == 0 || string(blockedBytes) == "null" {
				blockedBytes = []byte("[]")
			}
			_, _ = pool.Exec(c.Context(), `
INSERT INTO im_directory_sync_runs (id, workspace_id, provider, plan_summary, blocked_codes, applied_count, status)
VALUES ($1, $2, $3, $4::jsonb, $5::jsonb, 0, $6)`,
				runID, body.WorkspaceID, body.Provider, summaryBytes, blockedBytes, status)
		}
		return c.JSON(fiber.Map{"id": runID, "status": status, "plan": plan})
	})

	// ---- DF-24: Deterministic Blueprint Condition Normalizer ----
	api.Post("/factories/normalize-condition", func(c fiber.Ctx) error {
		var body struct {
			Operator string `json:"operator"`
			Value    any    `json:"value"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		op, val, changes, err := definition.NormalizeCondition(body.Operator, body.Value)
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"operator": op, "value": val, "changes": changes})
	})
}
