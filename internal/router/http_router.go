// Package router wires HTTP endpoints for the Gateway.
package router

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/console"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
)

// RegisterRoutes attaches all headless API endpoints to the Fiber app.
//
// F2 wires only the routing structure + placeholder auth. Full request
// handling (validation, Asynq enqueue, response shapes) is in F2 task 12+.
//
// F5 augments the approval endpoint via the optional approvalDeps:
// when supplied, the F5 variant (RegisterApprovalRoutesWithDeps) replaces
// the F4 baseline so create-time notification + idempotency are wired.
// validTaskID enforces the documented shape for a caller-supplied task id.
//
// The task id is ALSO the budget key, so accepting an arbitrary string would
// let one caller name a task that another caller is already spending against.
// runStatusToSPA maps the gateway's internal run status to the enum the
// admin console SPA expects. The gateway stores QUEUED/RUNNING/COMPLETED/
// FAILED/CANCELLED/ORPHANED; the SPA declares
// PENDING/QUEUED/RUNNING/DONE/ERROR/CANCELLED. Two-way translation
// keeps both sides free to pick a name that reads well in their own logs.
func runStatusToSPA(s string) string {
	switch s {
	case cluster.RunCompleted:
		return "DONE"
	case cluster.RunFailed:
		return "ERROR"
	case cluster.RunRunning:
		return "RUNNING"
	case cluster.RunQueued:
		return "QUEUED"
	case cluster.RunCancelled:
		return "CANCELLED"
	default:
		return s
	}
}

func promptPreview(prompt string) string {
	if len(prompt) > 80 {
		return prompt[:80] + "..."
	}
	return prompt
}

func validTaskID(id string) bool {
	if len(id) < 5 || len(id) > 128 || !strings.HasPrefix(id, "tsk_") {
		return false
	}
	for _, r := range id[4:] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

func RegisterRoutes(app *fiber.App, api fiber.Router, hub *stream.Hub, sched queue.Enqueuer, idem *idempotency.InMemoryStore, idp auth.IdentityProvider, ledger audit.Ledger, allowlist []string, prov knowledge.Provider, approvalDeps *ApprovalDeps, tb budget.TaskBudget, runs cluster.RunStore) {
	runStarters = runs
	if approvalDeps != nil && approvalDeps.RunStore != nil {
		runStarters = approvalDeps.RunStore
	}
	if prov == nil {
		prov = knowledge.Noop{}
	}
	if api == nil {
		return
	}
	// Anonymous: /healthz
	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })

	// Authenticated API. api comes from NewAPIGroup (see api_group.go): the
	// auth + audit chain is attached to the group BEFORE any route is
	// registered, so it covers every /api/v1 path (P0-C1).

	// F-learnings Task 7: advertise runtime services the way OpenHands
	// server_info.runtime_services does - clients must never guess which
	// backends exist or how to reach them. Behind the api group middleware
	// (R1: every non-/healthz surface is authenticated).
	//
	// runtime_services advertises the CONTRIBUTED stack (what this build is
	// wired around), not liveness - a down NATS still reports the bus it is
	// built on; reachability/freshness is /status's job. versions come from
	// build-time env so they cannot drift from the binary.
	api.Get("/server_info", func(c fiber.Ctx) error {
		version := "dev"
		if v := os.Getenv("AEGIS_GATEWAY_VERSION"); v != "" {
			version = v
		}
		consoleVersion := "dev"
		if v := os.Getenv("AEGIS_CONSOLE_VERSION"); v != "" {
			consoleVersion = v
		}
		return c.JSON(fiber.Map{
			"version": version,
			"runtime_services": fiber.Map{
				"bus":     "nats-jetstream",
				"queue":   "asynq/redis",
				"ledger":  "postgres",
				"console": consoleVersion,
			},
		})
	})

	// POST /api/v1/runs — dispatch a new run
	api.Post("/runs", func(c fiber.Ctx) error {
		start := time.Now()
		defer func() { metrics.Default.ObserveDispatchLatencySeconds(time.Since(start).Seconds()) }()
		var body struct {
			WorkspaceID    string         `json:"workspace_id"`
			PrincipalID    string         `json:"principal_id"`
			Prompt         string         `json:"prompt"`
			Profile        string         `json:"profile"`
			Context        map[string]any `json:"context,omitempty"`
			IdempotencyKey string         `json:"idempotency_key,omitempty"`
			NodeID         string         `json:"node_id,omitempty"`
			CallbackURL    string         `json:"callback_url,omitempty"`
			// TaskID lets several runs share one task. The task is the unit the
			// budget, the delegation depth and the cancel-tree all operate on
			// (arch 10.5), so a caller that wants those to span runs has to be
			// able to name it. Omitted => a fresh task for this run.
			TaskID string `json:"task_id,omitempty"`
			// BudgetUSD is the task's spend ceiling in dollars. Optional; zero
			// means "no ceiling recorded", which is not the same as "unlimited"
			// enforcement - unbudgeted tasks simply cannot be charged.
			BudgetUSD float64 `json:"budget_usd,omitempty"`
			Engine         string   `json:"engine,omitempty"` // coding agent: claude|codex|agy|acp
			Model          string   `json:"model,omitempty"`
			ReasoningLevel string   `json:"reasoning_level,omitempty"`
			SessionID      string   `json:"session_id,omitempty"`
			RunnerLabels   []string `json:"runner_labels,omitempty"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).SendString(`{"error":"invalid body"}`)
		}
		// Before the idempotency lookup, which would otherwise return a run ID
		// from the other workspace.
		if !canAccessWorkspace(c, body.WorkspaceID) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "workspace_access_denied"})
		}
		if body.TaskID != "" && runs != nil {
			recs, err := runs.ListByTask(body.TaskID)
			if err != nil {
				log.Printf("router: task %s lookup failed: %v", body.TaskID, err)
				return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "run store unavailable"})
			}
			if !canAccessRuns(c, recs) {
				return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown task " + body.TaskID})
			}
		}
		// F17-Δ4 #2 + Δ7 #38: reject suspended callers and revoked sessions at intake.
		if p, ok := auth.PrincipalFrom(c); ok && IsPrincipalSuspended(p.ID) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "principal_suspended"})
		}
		if sid := strings.TrimSpace(c.Get("X-Session-Id")); sid != "" && IsSessionRevoked(sid) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "session_revoked"})
		}
		if body.PrincipalID != "" && IsPrincipalSuspended(body.PrincipalID) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "principal_suspended"})
		}
		// §8.1: the key is mandatory, from the header or the body.
		idemKey := strings.TrimSpace(body.IdempotencyKey)
		if h := strings.TrimSpace(c.Get("Idempotency-Key")); h != "" {
			if idemKey != "" && idemKey != h {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Idempotency-Key header and body differ", "code": "idempotency_conflict"})
			}
			idemKey = h
		}
		if idemKey == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Idempotency-Key header (or idempotency_key) is required", "code": "idempotency_key_required"})
		}
		// Lane classifier (Task 2)
		lane := ClassifyLane(body.Prompt, LoadLaneKeywords())
		// Generate run_id (ULID)
		runID := "run_" + newULID()
		// Idempotency: ONE atomic check-and-reserve.
		//
		// A separate Get + Put is a TOCTOU race: every concurrent caller with the
		// same key missed the Get, minted its own run_id, and dispatched — one key
		// produced up to 11 runs in internal/router/idempotency_race_test.go.
		// Reserve fuses the check and the write, and its winner/loser verdict is
		// honoured here instead of being discarded.
		accepted := false
		if idem != nil {
			if existing, created := idem.Reserve(body.WorkspaceID, idemKey, runID); !created {
				return c.Status(fiber.StatusOK).JSON(fiber.Map{
					"run_id":            existing,
					"status":            "QUEUED",
					"delivery":          "webhook",
					"idempotent_replay": true,
				})
			}
			// A dispatch that fails below never became a run: keeping the claim
			// would answer the caller's retry with a run ID that does not exist.
			defer func() {
				if !accepted {
					idem.Release(body.WorkspaceID, idemKey, runID)
				}
			}()
		}
		// Enqueue (Task 3)
		ctxMap := cloneContext(body.Context)
		dl := 150 * time.Millisecond
		if lane == LaneSlow {
			dl = 400 * time.Millisecond
		}
		// F12 D6: relevance precheck — skip Step-0 grounding retrieval for
		// short prompts or workspaces without knowledge, saving tokens/cost
		// (Budget, N3). wsHasKnowledge defaults to true until the F12.1+
		// per-workspace cache lands.
		if knowledge.NeedsGrounding(body.Prompt, string(lane), true) {
			snippets, _ := prov.Retrieve(c.Context(), knowledge.RetrieveQuery{
				WorkspaceID: body.WorkspaceID,
				Query:       body.Prompt,
				Deadline:    dl,
			})
			result := "hit"
			if len(snippets) == 0 {
				result = "miss"
			}
			metrics.Default.IncKnowledgeRetrieval(body.WorkspaceID, result)
			// F12 D2: when a codegraph provider is configured, resolve
			// precise source references and append a "Sources:" section
			// to the grounding block. Nil provider degrades to the
			// existing JoinGrounding (N3 fail-open for auxiliary).
			var g string
			if approvalDeps != nil && approvalDeps.Codegraph != nil {
				refs, _ := approvalDeps.Codegraph.Resolve(c.Context(), knowledge.RetrieveQuery{
					WorkspaceID: body.WorkspaceID,
					Query:       body.Prompt,
				})
				g = knowledge.JoinGroundingWithSources(snippets, refs)
			} else {
				g = knowledge.JoinGrounding(snippets)
			}
			if g != "" {
				if ctxMap == nil {
					ctxMap = map[string]any{}
				}
				ctxMap["grounding"] = g
			} else {
				delete(ctxMap, "grounding")
			}
		} else {
			delete(ctxMap, "grounding")
		}
		taskID := body.TaskID
		if taskID == "" {
			taskID = "tsk_" + newULID()
		} else if !validTaskID(taskID) {
			return c.Status(fiber.StatusBadRequest).SendString(`{"error":"task_id must match tsk_[A-Za-z0-9_]+"}`)
		}
		// Record the ceiling BEFORE the run is enqueued, so the very first
		// run.finished event already has a limit to charge against. Setting it
		// after enqueue would let a fast run finish uncharged.
		//
		// A task that ALREADY has a ceiling keeps it. Otherwise a second run
		// could raise the limit its own task is being held to, which is exactly
		// the direction an over-spending agent would want. Lowering is also
		// refused, so the rule stays simple and one-directional: first writer
		// sets it, the operator changes it (a separate admin path).
		if tb != nil && body.BudgetUSD > 0 {
			if existing := tb.Limit(taskID); existing > 0 {
				log.Printf("router: task %s already has a ceiling of %d tenths; ignoring budget_usd=%v on this dispatch", taskID, existing, body.BudgetUSD)
			} else {
				tb.SetLimit(taskID, budget.TenthsFromUSD(body.BudgetUSD))
			}
		}
		// Register the run in the task tree at dispatch, not on first event:
		// otherwise GET /tasks/:id reports an empty tree for a run the caller
		// has just been told was accepted.
		if runs != nil {
			// From the token: principal_id in the body is the caller's claim.
			startedBy := ""
			if p, ok := auth.PrincipalFrom(c); ok {
				startedBy = p.ID
			}
			runs.SetRecord(cluster.RunRecord{
				RunID:         runID,
				TaskID:        taskID,
				WorkspaceID:   body.WorkspaceID,
				Status:        cluster.RunQueued,
				Lane:          string(lane),
				PromptPreview: promptPreview(body.Prompt),
				StartedBy:     startedBy,
				CreatedAt:     time.Now(),
			})
		}
		task := queue.DispatchTask{
			WorkspaceID: body.WorkspaceID,
			PrincipalID: body.PrincipalID,
			TaskID:      taskID,
			// Tenant placeholder; F3.5 replaces with the real OIDC tenant claim.
			TenantID:  "tnt_default",
			RunID:     runID,
			Lane:      string(lane),
			Prompt:    body.Prompt,
			Engine:         body.Engine,
			Model:          body.Model,
			ReasoningLevel: body.ReasoningLevel,
			SessionID:      body.SessionID,
			// F17 §8.1: profile used to be parsed then silently dropped.
			Profile:      body.Profile,
			RunnerLabels: cluster.SanitizeLabels(body.RunnerLabels),
			Context:      ctxMap,
		}
		if p, ok := auth.PrincipalFrom(c); ok {
			task.DeptID = p.DeptID
			if task.DeptID == "" {
				task.DeptID = auth.DeptFromGroups(p.Groups)
			}
			if task.Context == nil {
				task.Context = map[string]any{}
			}
			if _, exists := task.Context["origin_kind"]; !exists {
				task.Context["origin_kind"] = string(p.Kind)
			}
			// F17-Δ20 #288 + Δ24 #397: record write attribution & structured title.
			attr := cluster.WriteAttribution{
				PrincipalID: p.ID,
				ClientID:    c.Get("X-Client-Id"),
				Action:      "run.dispatch",
				At:          time.Now().UTC(),
			}
			task.Context["write_attribution"] = attr.PrincipalID + ":" + attr.Action
			if title := cluster.SuggestStructuredTitle(body.Prompt, 48); title != "" {
				task.Context["structured_title"] = title
			}
		}
		mcpAgentID := body.PrincipalID
		if p, ok := auth.PrincipalFrom(c); ok && p.ID != "" {
			mcpAgentID = p.ID
		}
		var injectedMCP map[string]MCPServerSpec
		if DispatchMCPServersForAgentHook != nil {
			injectedMCP = DispatchMCPServersForAgentHook(body.Engine, mcpAgentID)
		} else if DispatchMCPServersHook != nil {
			injectedMCP = DispatchMCPServersHook(body.Engine)
		}
		if len(injectedMCP) > 0 {
			if task.Context == nil {
				task.Context = map[string]any{}
			}
			if _, exists := task.Context["mcp_servers"]; !exists {
				task.Context["mcp_servers"] = injectedMCP
			}
		}
		failRun := func() {
			if runs != nil {
				runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: taskID, WorkspaceID: body.WorkspaceID, Status: cluster.RunFailed})
			}
		}
		if sched == nil {
			failRun()
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"scheduler not configured"}`)
		}
		if _, err := sched.Enqueue(c.Context(), task); err != nil {
			failRun()
			return c.Status(fiber.StatusInternalServerError).SendString(`{"error":"enqueue failed"}`)
		}
		accepted = true
		metrics.Default.IncDispatch()
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
			"run_id":   runID,
			"task_id":  taskID,
			"status":   "QUEUED",
			"delivery": "webhook",
			"lane":     string(lane),
		})
	})

	// GET /api/v1/runs — list every run the gateway knows about, newest first.
	// Used by the admin console Runs screen. Supports optional ?limit=&offset=
	// or ?cursor= pagination (F17-Δ10 #75) while preserving default full list.
	api.Get("/runs", func(c fiber.Ctx) error {
		limitRaw := strings.TrimSpace(c.Query("limit"))
		offsetRaw := strings.TrimSpace(c.Query("offset"))
		cursorRaw := strings.TrimSpace(c.Query("cursor"))
		if limitRaw == "" && offsetRaw == "" && cursorRaw == "" {
			items, err := listRunSummaries(c, runs, approvalDeps)
			if err != nil {
				log.Printf("router: GET /api/v1/runs failed: %v", err)
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "run_store_unavailable", "detail": err.Error()})
			}
			return c.JSON(fiber.Map{"items": items})
		}
		store := runs
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			store = approvalDeps.RunStore
		}
		var all []cluster.RunRecord
		if store != nil {
			var err error
			all, err = store.ListAll()
			if err != nil {
				log.Printf("router: GET /api/v1/runs (paged) failed: %v", err)
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "run_store_unavailable", "detail": err.Error()})
			}
			all = accessibleRuns(c, all)
		}
		offset := 0
		if offsetRaw != "" {
			offset, _ = strconv.Atoi(offsetRaw)
		} else if cursorRaw != "" {
			offset, _ = strconv.Atoi(cursorRaw)
		}
		limit, _ := strconv.Atoi(limitRaw)
		page := cluster.PageRunRecords(all, offset, limit)
		items := make([]fiber.Map, 0, len(page.Items))
		for _, rec := range page.Items {
			items = append(items, runSummaryMap(rec))
		}
		resp := fiber.Map{
			"items":  items,
			"total":  page.Total,
			"offset": page.Offset,
			"limit":  page.Limit,
		}
		if page.Offset+len(page.Items) < page.Total {
			resp["next_cursor"] = strconv.Itoa(page.Offset + len(page.Items))
		}
		return c.JSON(resp)
	})

	// GET /api/v1/runs/search — bounded keyword search over runs (F17-Δ10 #74).
	// Registered BEFORE /runs/:id so "search" is never shadowed by :id.
	api.Get("/runs/search", func(c fiber.Ctx) error {
		q := strings.TrimSpace(c.Query("q"))
		limit, _ := strconv.Atoi(c.Query("limit", "20"))
		offset, _ := strconv.Atoi(c.Query("offset", "0"))
		if offset < 0 {
			offset = 0
		}
		store := runs
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			store = approvalDeps.RunStore
		}
		var all []cluster.RunRecord
		if store != nil {
			var err error
			all, err = store.ListAll()
			if err != nil {
				log.Printf("router: GET /api/v1/runs/search failed: %v", err)
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "run_store_unavailable", "detail": err.Error()})
			}
			all = accessibleRuns(c, all)
		}
		docs := make([]knowledge.SessionDoc, 0, len(all))
		byID := make(map[string]cluster.RunRecord, len(all))
		for _, rec := range all {
			byID[rec.RunID] = rec
			docs = append(docs, knowledge.SessionDoc{
				SessionID: rec.RunID,
				Title:     rec.RunID + " " + rec.WorkspaceID + " " + rec.Lane + " " + rec.Status,
				Body:      rec.PromptPreview,
			})
		}
		hits := knowledge.SearchSessionDocs(docs, q, offset, limit)
		items := make([]fiber.Map, 0, len(hits))
		for _, h := range hits {
			if rec, ok := byID[h.SessionID]; ok {
				items = append(items, runSummaryMap(rec))
			}
		}
		return c.JSON(fiber.Map{
			"items": items,
			"query": q,
			"total": len(hits),
		})
	})

	api.Get("/audit", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"items": listAuditItems(c, ledger)})
	})
	registerAuditVerifyRoute(api, ledger)

	// GET /api/v1/runs/:id — run state (run completion: reads the
	// RunStore populated by the NATS consumer on run events).
	api.Get("/runs/:id", func(c fiber.Ctx) error {
		runID := c.Params("id")
		status := "UNKNOWN"
		store := runs
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			store = approvalDeps.RunStore
		}
		resp := fiber.Map{
			"id":     runID,
			"run_id": runID,
			"status": status,
		}
		if store != nil {
			if rec, ok := store.Record(runID); ok {
				if !canAccessWorkspace(c, rec.WorkspaceID) {
					return c.JSON(resp) // same answer as an unknown run
				}
				resp["status"] = rec.Status
				if rec.WorkspaceID != "" {
					resp["workspace_id"] = rec.WorkspaceID
				}
				if rec.Lane != "" {
					resp["lane"] = rec.Lane
				}
				if rec.PromptPreview != "" {
					resp["prompt_preview"] = rec.PromptPreview
				}
				ts := rec.CreatedAt
				if ts.IsZero() {
					ts = rec.UpdatedAt
				}
				if !ts.IsZero() {
					resp["created_at"] = ts.UTC().Format(time.RFC3339Nano)
				}
			} else if s, ok := store.Get(runID); ok {
				resp["status"] = s
			}
		}
		return c.JSON(resp)
	})

	// Admin Console /api/v1/principals & /api/v1/workspaces (gated by admin flag).
	registerAdminConsoleDataRoutes(api, ledger)

	// POST /api/v1/runs/:id/await — block until done
	api.Post("/runs/:id/await", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"await not yet implemented"}`)
	})

	// POST /api/v1/runs/:id/interrupt — SIGINT
	api.Post("/runs/:id/interrupt", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusNotImplemented).SendString(`{"error":"interrupt not yet implemented"}`)
	})

	// POST /api/v1/runs/:id/cancel — stop a single live run via F7 NATS cancel channel.
	api.Post("/runs/:id/cancel", func(c fiber.Ctx) error {
		runID := strings.TrimSpace(c.Params("id"))
		store := runs
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			store = approvalDeps.RunStore
		}
		if store == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "run store not configured"})
		}
		rec, ok := store.Record(runID)
		if !ok {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown run " + runID})
		}
		principal, _ := auth.PrincipalFrom(c)
		if !canAccessWorkspace(c, rec.WorkspaceID) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown run " + runID})
		}
		if !cluster.Stoppable(rec.Status) {
			return c.JSON(fiber.Map{
				"run_id":           runID,
				"status":           runStatusToSPA(rec.Status),
				"cancelled":        false,
				"already_terminal": true,
				"cancelled_by":     principal.ID,
			})
		}
		if err := EmitRunCancel(c.Context(), rec.WorkspaceID, runID); err != nil {
			// The agent was not told to stop, so do not claim that it was.
			log.Printf("router: run.cancel for %s failed: %v", runID, err)
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "cancel_not_delivered", "run_id": runID})
		}
		store.SetRecord(cluster.RunRecord{
			RunID:       runID,
			TaskID:      rec.TaskID,
			WorkspaceID: rec.WorkspaceID,
			Status:      cluster.RunCancelled,
		})
		metrics.Default.IncIntervention(rec.WorkspaceID, rec.Lane, "cancel")
		if RunCancelledHook != nil {
			RunCancelledHook(c.Context(), runID, principal.ID)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: rec.WorkspaceID,
				TaskID:      rec.TaskID,
				RunID:       runID,
				PrincipalID: principal.ID,
				Action:      "run.cancel",
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{
			"run_id":           runID,
			"status":           "CANCELLED",
			"cancelled":        true,
			"already_terminal": false,
			"cancelled_by":     principal.ID,
		})
	})

	// GET /api/v1/runs/:id/events — SSE stream
	api.Get("/runs/:id/events", func(c fiber.Ctx) error {
		runID := c.Params("id")
		store := runs
		if approvalDeps != nil && approvalDeps.RunStore != nil {
			store = approvalDeps.RunStore
		}
		if !canAccessRun(c, store, runID) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown run " + runID})
		}
		lastEventID := c.Get("Last-Event-ID")
		h := stream.NewHandler(hub)
		// Bridge fiber.Ctx to net/http via adaptor.HTTPHandler so we can
		// delegate to the existing stream.Handler.ServeSSE (net/http).
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = h.ServeSSE(w, r, runID, lastEventID)
		}))(c)
	})

	// GET /api/v1/tasks/:id — the run tree plus what the task has spent.
	//
	// A task is the unit the budget, the delegation depth and the cancel-tree
	// all operate on (arch 10.5), so this is the endpoint an operator looks at
	// to answer "what is this task doing and what is it costing me".
	api.Get("/tasks/:id", func(c fiber.Ctx) error {
		taskID := c.Params("id")
		if runs == nil {
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"run store not configured"}`)
		}
		records, listErr := runs.ListByTask(taskID)
		if listErr != nil {
			// An unreadable store must not render as "this task has done
			// nothing": that is a claim about the task, not about the store.
			log.Printf("router: task %s lookup failed: %v", taskID, listErr)
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"run store unavailable"}`)
		}

		var limit, spent int
		if tb != nil {
			limit = tb.Limit(taskID)
			spent = tb.Spent(taskID)
		}
		// A task nobody has ever seen is a 404, not an empty 200: otherwise a
		// typo in the id looks like a task that exists and has done nothing.
		if len(records) == 0 && limit == 0 {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown task " + taskID})
		}

		// A caller who cannot see the task's workspace must not learn the task
		// exists, so this is a 404 rather than a 403. A task with a ceiling but
		// no runs has no known workspace: admins only.
		principal, _ := auth.PrincipalFrom(c)
		if !canAccessRuns(c, records) || (len(records) == 0 && !authz.HasAdminFlag(principal)) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown task " + taskID})
		}
		ws := ""
		for _, r := range records {
			if r.WorkspaceID != "" {
				ws = r.WorkspaceID
				break
			}
		}

		counts := map[string]int{}
		for _, r := range records {
			counts[r.Status]++
		}
		runtimeMs, runtimeTenths := 0, 0
		if ra, ok := tb.(budget.RuntimeAccounting); ok {
			var ms int64
			ms, runtimeTenths = ra.RuntimeTotals(taskID)
			runtimeMs = int(ms)
		}
		remaining := 0
		if limit > 0 {
			remaining = limit - spent
			if remaining < 0 {
				remaining = 0
			}
		}
		return c.JSON(fiber.Map{
			"task_id":       taskID,
			"workspace_id":  ws,
			"runs":          records,
			"run_count":     len(records),
			"status_counts": counts,
			"budget": fiber.Map{
				"limit_tenths":     limit,
				"spent_tenths":     spent,
				"remaining_tenths": remaining,
				"runtime_ms":       runtimeMs,
				"runtime_tenths":   runtimeTenths,
			},
		})
	})

	// POST /api/v1/tasks/:id/cancel — stop the whole task.
	api.Post("/tasks/:id/cancel", func(c fiber.Ctx) error {
		taskID := c.Params("id")
		if runs == nil {
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"run store not configured"}`)
		}
		records, listErr := runs.ListByTask(taskID)
		if listErr != nil {
			// An unreadable store must not render as "this task has done
			// nothing": that is a claim about the task, not about the store.
			log.Printf("router: task %s lookup failed: %v", taskID, listErr)
			return c.Status(fiber.StatusServiceUnavailable).SendString(`{"error":"run store unavailable"}`)
		}
		if len(records) == 0 {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown task " + taskID})
		}
		ws := ""
		for _, r := range records {
			if r.WorkspaceID != "" {
				ws = r.WorkspaceID
				break
			}
		}
		principal, _ := auth.PrincipalFrom(c)
		if !canAccessRuns(c, records) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown task " + taskID})
		}

		// Only live runs are cancelled and counted. A run that already
		// completed is not "killed" by a later cancel, and re-publishing a
		// cancel for it would be noise on the wire.
		killed, undelivered := 0, 0
		for _, r := range records {
			if !cluster.Stoppable(r.Status) {
				continue
			}
			if err := EmitRunCancel(c.Context(), ws, r.RunID); err != nil {
				log.Printf("router: task %s run.cancel for %s failed: %v", taskID, r.RunID, err)
				undelivered++
				continue
			}
			runs.SetRecord(cluster.RunRecord{RunID: r.RunID, Status: cluster.RunCancelled})
			killed++
		}
		if err := EmitTaskCancelled(c.Context(), ws, taskID, principal.ID, killed); err != nil {
			log.Printf("router: task %s cancelled event failed: %v", taskID, err)
		}
		status := fiber.StatusOK
		if undelivered > 0 {
			status = fiber.StatusServiceUnavailable
		}
		return c.Status(status).JSON(fiber.Map{
			"task_id":      taskID,
			"runs_failed":  undelivered,
			"cancelled_by": principal.ID,
			"runs_killed":  killed,
			"runs_total":   len(records),
		})
	})

	// F5: when approval deps are supplied, mount the F5 approval variant
	// (idempotency + notify on create) instead of the F4 baseline.
	if approvalDeps != nil && approvalDeps.Store != nil {
		RegisterApprovalRoutesWithDeps(api, approvalDeps.Store, approvalDeps.Idem, approvalDeps.Notifier, approvalDeps.Routing, ledger)
	}

	// F5b: Admin Console SPA. The P0-C2 fix changed the auth gate
	// to require a verified principal (HMAC + agent.admin.console
	// claim). The P2-F5b fix splits the gate so the SPA entry point
	// (/admin/) is reachable by browsers (which send no Authorization
	// on initial navigation); only /admin/api/* (the data plane) is
	// gated. Internal-admin deployment must keep /admin behind a VPN
	// or SSO gateway per the existing F4 design D3.
	apiV1 := app.Group("/admin/api", auth.RequireBearerHandler(idp), authz.RequireAdminFlag)
	apiV1.Get("/runs", func(c fiber.Ctx) error {
		items, err := listRunSummaries(c, runs, approvalDeps)
		if err != nil {
			log.Printf("router: GET /admin/api/runs failed: %v", err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "run_store_unavailable", "detail": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items})
	})
	apiV1.Get("/principals", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Post("/principals/:id/suspend", func(c fiber.Ctx) error { return c.Status(fiber.StatusNoContent).SendString("") })
	apiV1.Get("/workspaces", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Get("/nodes", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": []any{}}) })
	apiV1.Get("/audit", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"items": listAuditItems(c, ledger)})
	})
	app.Use("/admin", ConsoleCSPMiddleware())
	console.Mount(app, "/admin")
}

func runSummaryMap(rec cluster.RunRecord) fiber.Map {
	ts := rec.UpdatedAt
	if ts.IsZero() {
		ts = rec.CreatedAt
	}
	return fiber.Map{
		"id":             rec.RunID,
		"workspace_id":   rec.WorkspaceID,
		"status":         runStatusToSPA(rec.Status),
		"lane":           rec.Lane,
		"prompt_preview": rec.PromptPreview,
		"started_by":     rec.StartedBy,
		"created_at":     ts.UTC().Format(time.RFC3339Nano),
	}
}

func listRunSummaries(c fiber.Ctx, runs cluster.RunStore, approvalDeps *ApprovalDeps) ([]fiber.Map, error) {
	items := []fiber.Map{}
	store := runs
	if approvalDeps != nil && approvalDeps.RunStore != nil {
		store = approvalDeps.RunStore
	}
	if store == nil {
		return items, nil
	}
	recs, err := store.ListAll()
	if err != nil {
		return nil, err
	}
	for _, rec := range accessibleRuns(c, recs) {
		items = append(items, runSummaryMap(rec))
	}
	return items, nil
}

func mapAuditOutcome(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "deny", "denied", "auto_deny", "forbidden":
		return "deny"
	case "error", "failed", "fail":
		return "error"
	default:
		return "ok"
	}
}

func listAuditItems(c fiber.Ctx, ledger audit.Ledger) []fiber.Map {
	items := []fiber.Map{}
	if ledger == nil {
		return items
	}
	qFilter := strings.ToLower(strings.TrimSpace(c.Query("q")))
	actorFilter := strings.TrimSpace(c.Query("actor"))
	wsFilter := strings.TrimSpace(c.Query("workspace"))
	actionFilter := strings.ToLower(strings.TrimSpace(c.Query("action")))
	outcomeFilter := strings.ToLower(strings.TrimSpace(c.Query("outcome")))
	limit, _ := strconv.Atoi(c.Query("limit", "500"))
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	var sinceTime, untilTime time.Time
	if s := strings.TrimSpace(c.Query("since")); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			sinceTime = t
		} else if t, err := time.Parse("2006-01-02T15:04", s); err == nil {
			sinceTime = t
		}
	}
	if u := strings.TrimSpace(c.Query("until")); u != "" {
		if t, err := time.Parse(time.RFC3339, u); err == nil {
			untilTime = t
		} else if t, err := time.Parse("2006-01-02T15:04", u); err == nil {
			untilTime = t
		}
	}

	type rowEntry struct {
		id       string
		ev       audit.Event
		prevHash string
		rowHash  string
	}
	var rows []rowEntry
	if chain, err := ledger.ReplayChain(c.Context(), 0, limit); err == nil && len(chain) > 0 {
		for _, r := range chain {
			rows = append(rows, rowEntry{
				id:       "aud_" + strconv.FormatInt(r.Seq, 10),
				ev:       r.Event,
				prevHash: audit.EncodeHash(r.PrevHash),
				rowHash:  audit.EncodeHash(r.RowHash),
			})
		}
	} else if evs, err := ledger.Replay(c.Context(), 0, limit); err == nil {
		for i, ev := range evs {
			rows = append(rows, rowEntry{id: fmt.Sprintf("aud_%d", i+1), ev: ev})
		}
	}

	for i := len(rows) - 1; i >= 0; i-- {
		ev := rows[i].ev
		mappedOutcome := mapAuditOutcome(ev.Outcome)
		if actorFilter != "" && ev.PrincipalID != actorFilter {
			continue
		}
		if wsFilter != "" && ev.WorkspaceID != wsFilter {
			continue
		}
		if actionFilter != "" && !strings.Contains(strings.ToLower(ev.Action), actionFilter) {
			continue
		}
		if outcomeFilter != "" && outcomeFilter != "all" && mappedOutcome != outcomeFilter {
			continue
		}
		if !sinceTime.IsZero() && ev.OccurredAt.Before(sinceTime) {
			continue
		}
		if !untilTime.IsZero() && ev.OccurredAt.After(untilTime) {
			continue
		}
		detail := ev.Command
		if detail == "" && ev.RunID != "" {
			detail = ev.RunID
		}
		if qFilter != "" {
			hay := strings.ToLower(ev.Action + " " + ev.PrincipalID + " " + ev.WorkspaceID + " " + detail + " " + ev.Outcome + " " + ev.RunID + " " + ev.TaskID + " " + ev.ApprovalID)
			if !strings.Contains(hay, qFilter) {
				continue
			}
		}
		row := fiber.Map{
			"id":           rows[i].id,
			"ts":           ev.OccurredAt.UTC().Format(time.RFC3339Nano),
			"principal_id": ev.PrincipalID,
			"workspace_id": ev.WorkspaceID,
			"action":       ev.Action,
			"outcome":      mappedOutcome,
			"detail":       detail,
		}
		if len(ev.AuthorityChain) > 0 {
			row["authority_chain"] = ev.AuthorityChain
		}
		if ev.RunID != "" {
			row["run_id"] = ev.RunID
		}
		if ev.TaskID != "" {
			row["task_id"] = ev.TaskID
		}
		if ev.ApprovalID != "" {
			row["approval_id"] = ev.ApprovalID
		}
		if ev.RunStartedBy != "" {
			row["run_started_by"] = ev.RunStartedBy
		}
		if ev.DeptID != "" {
			row["dept_id"] = ev.DeptID
		}
		if ev.TenantID != "" {
			row["tenant_id"] = ev.TenantID
		}
		if ev.FeatureFlag != "" {
			row["feature_flag"] = ev.FeatureFlag
		}
		if rows[i].prevHash != "" {
			row["prev_hash"] = rows[i].prevHash
		}
		if rows[i].rowHash != "" {
			row["row_hash"] = rows[i].rowHash
		}
		items = append(items, row)
	}
	return items
}

// ApprovalDeps carries the F5 approval dependencies for the RegisterRoutes
// call. When fully configured (at minimum Store is non-nil), the F5 variant
// of the approval endpoints replaces the F4 baseline so that create-time
// notifications + idempotency are wired.
type ApprovalDeps struct {
	Store    ApprovalStore
	Idem     approval.IdempotencyStore
	Notifier approval.Notifier
	Routing  *approval.RoutingConfig

	// Webhook receiver: when configured, also mounts
	// POST /api/v1/webhooks/approvals. Verifier required; Dispatch/Idem
	// optional.

	// Codegraph (F12 D2): optional codebase-graph provider. When set, the
	// Step-0 grounding block appends a "Sources:" section with precise
	// file references. Nil degrades to the existing JoinGrounding (N3).
	Codegraph knowledge.CodegraphProvider

	// RunStore (run completion): optional per-run status store read by
	// GET /runs/:id. Nil degrades the endpoint to the UNKNOWN stub.
	RunStore cluster.RunStore

	// GateHook (F16-D5): called after a gate approval decision is persisted.
	// Never fabricate a gate approval via the generic /approvals endpoint.
	GateHook func(ctx context.Context, a capability.Approval) error
}

func cloneContext(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// newULID returns a fresh 26-char Crockford base32 ULID.
func newULID() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	out := make([]byte, 26)
	ts := time.Now().UnixMilli()
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[ts&0x1f]
		ts >>= 5
	}
	for i := 10; i < 26; i++ {
		var b [1]byte
		_, _ = rand.Read(b[:])
		out[i] = alphabet[int(b[0])&0x1f]
	}
	return string(out)
}
