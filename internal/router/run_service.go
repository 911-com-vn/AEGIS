package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

// RunService starts and stops runs for a verified principal. The REST routes
// and the MCP tools both go through it, so neither can skip a check.
//
// Its methods answer with an HTTP status and the response body.
type RunService struct {
	Runs      cluster.RunStore
	Queue     queue.Enqueuer
	Idem      *idempotency.InMemoryStore
	Ledger    audit.Ledger
	Knowledge knowledge.Provider
	Codegraph knowledge.CodegraphProvider
	Budget    budget.TaskBudget
}

// RunRequest is what a caller asks for when starting a run.
type RunRequest struct {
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
	BudgetUSD      float64  `json:"budget_usd,omitempty"`
	Engine         string   `json:"engine,omitempty"` // coding agent: claude|codex|agy|acp
	Model          string   `json:"model,omitempty"`
	ReasoningLevel string   `json:"reasoning_level,omitempty"`
	SessionID      string   `json:"session_id,omitempty"`
	RunnerLabels   []string `json:"runner_labels,omitempty"`

	sessionID         string // X-Session-Id
	clientID          string // X-Client-Id
	idempotencyHeader string // Idempotency-Key
	parentRunID       string // checked by aegis_dispatch, never from the body
}

// Dispatch starts a run for p. 202 means it was queued; 200 means the
// idempotency key had already started one.
// RunQueuedHook, when set, is told about each run of a caller before it is
// queued: its prompt as given, and what was added after it.
var RunQueuedHook func(runID, workspaceID, prompt, added string)

// DispatchDocumentsHook, when set, returns passages of the documents of a
// workspace that fit a prompt, fenced.
var DispatchDocumentsHook func(ctx context.Context, workspaceID, task string) string

func (s *RunService) Dispatch(ctx context.Context, p auth.Principal, body RunRequest) (int, fiber.Map) {
	// Before the idempotency lookup, which would otherwise return a run ID
	// from the other workspace.
	if !principalCanAccess(p, body.WorkspaceID) {
		return fiber.StatusForbidden, fiber.Map{"error": "workspace_access_denied"}
	}
	if body.TaskID != "" && s.Runs != nil {
		recs, err := s.Runs.ListByTask(body.TaskID)
		if err != nil {
			log.Printf("router: task %s lookup failed: %v", body.TaskID, err)
			return fiber.StatusServiceUnavailable, fiber.Map{"error": "run store unavailable"}
		}
		if !principalCanAccessAll(p, recs) {
			return fiber.StatusNotFound, fiber.Map{"error": "unknown task " + body.TaskID}
		}
	}
	if p.ServiceAccountID != "" {
		body.PrincipalID = p.ServiceAccountID // checked again, and charged, at dispatch
	}
	// F17-Δ4 #2 + Δ7 #38: reject suspended callers and revoked sessions at intake.
	if IsPrincipalSuspended(p.ID) {
		return fiber.StatusForbidden, fiber.Map{"error": "principal_suspended"}
	}
	if sid := body.sessionID; sid != "" && IsSessionRevoked(sid) {
		return fiber.StatusUnauthorized, fiber.Map{"error": "session_revoked"}
	}
	if body.PrincipalID != "" && IsPrincipalSuspended(body.PrincipalID) {
		return fiber.StatusForbidden, fiber.Map{"error": "principal_suspended"}
	}
	// §8.1: the key is mandatory, from the header or the body.
	idemKey := strings.TrimSpace(body.IdempotencyKey)
	if h := body.idempotencyHeader; h != "" {
		if idemKey != "" && idemKey != h {
			return fiber.StatusBadRequest, fiber.Map{"error": "Idempotency-Key header and body differ", "code": "idempotency_conflict"}
		}
		idemKey = h
	}
	if idemKey == "" {
		return fiber.StatusBadRequest, fiber.Map{"error": "Idempotency-Key header (or idempotency_key) is required", "code": "idempotency_key_required"}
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
	if s.Idem != nil {
		if existing, created := s.Idem.Reserve(body.WorkspaceID, idemKey, runID); !created {
			return fiber.StatusOK, fiber.Map{
				"run_id":            existing,
				"status":            "QUEUED",
				"delivery":          "webhook",
				"idempotent_replay": true,
			}
		}
		// A dispatch that fails below never became a run: keeping the claim
		// would answer the caller's retry with a run ID that does not exist.
		defer func() {
			if !accepted {
				s.Idem.Release(body.WorkspaceID, idemKey, runID)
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
		snippets, _ := s.Knowledge.Retrieve(ctx, knowledge.RetrieveQuery{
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
		if s.Codegraph != nil {
			refs, _ := s.Codegraph.Resolve(ctx, knowledge.RetrieveQuery{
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
		return fiber.StatusBadRequest, fiber.Map{"error": "task_id must match tsk_[A-Za-z0-9_]+"}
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
	if s.Budget != nil && body.BudgetUSD > 0 {
		if existing := s.Budget.Limit(taskID); existing > 0 {
			log.Printf("router: task %s already has a ceiling of %d tenths; ignoring budget_usd=%v on this dispatch", taskID, existing, body.BudgetUSD)
		} else {
			s.Budget.SetLimit(taskID, budget.TenthsFromUSD(body.BudgetUSD))
		}
	}
	// Register the run in the task tree at dispatch, not on first event:
	// otherwise GET /tasks/:id reports an empty tree for a run the caller
	// has just been told was accepted.
	if s.Runs != nil {
		// From the token: principal_id in the body is the caller's claim.
		s.Runs.SetRecord(cluster.RunRecord{
			RunID:         runID,
			TaskID:        taskID,
			WorkspaceID:   body.WorkspaceID,
			Status:        cluster.RunQueued,
			Lane:          string(lane),
			PromptPreview: promptPreview(body.Prompt),
			StartedBy:     p.ID,
			Engine:        body.Engine,
			Model:         body.Model,
			NodeID:        body.NodeID,
			ParentRunID:   body.parentRunID,
			CreatedAt:     time.Now(),
		})
	}
	// Checked after the run is recorded: a cancel of the parent either finds this
	// run in the store, or has already marked the parent.
	if body.parentRunID != "" && s.Runs != nil && belowCancelled(s.Runs, body.parentRunID) {
		s.Runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: taskID, WorkspaceID: body.WorkspaceID, Status: cluster.RunCancelled})
		return fiber.StatusConflict, fiber.Map{"error": "delegation_rejected", "reason": "parent_cancelled", "task_id": taskID}
	}
	prompt := body.Prompt
	if DispatchMemoryHook != nil {
		// Others may go on with a session that is named here, and read it.
		person := ""
		if p.Kind == auth.KindHuman && body.SessionID == "" {
			person = p.ID
		}
		if m := DispatchMemoryHook(ctx, body.WorkspaceID, person); m != "" {
			prompt += "\n\n" + m
		}
	}
	// Nodes read the prompt only, so what was found for this run goes into it.
	if g, ok := ctxMap["grounding"].(string); ok && g != "" {
		prompt += "\n\n" + fence.Wrap("knowledge retrieved for this task", g)
	}
	if DispatchDocumentsHook != nil {
		if d := DispatchDocumentsHook(ctx, body.WorkspaceID, body.Prompt); d != "" {
			prompt += "\n\n" + d
		}
	}
	task := queue.DispatchTask{
		WorkspaceID: body.WorkspaceID,
		PrincipalID: body.PrincipalID,
		TaskID:      taskID,
		// Tenant placeholder; F3.5 replaces with the real OIDC tenant claim.
		TenantID:       "tnt_default",
		RunID:          runID,
		Lane:           string(lane),
		Prompt:         prompt,
		Engine:         body.Engine,
		Model:          body.Model,
		ReasoningLevel: body.ReasoningLevel,
		SessionID:      callerSession(body.WorkspaceID, p.ID, body.SessionID),
		// F17 §8.1: profile used to be parsed then silently dropped.
		Profile:      body.Profile,
		RunnerLabels: cluster.SanitizeLabels(body.RunnerLabels),
		Context:      ctxMap,
	}
	if p.ID != "" {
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
			ClientID:    body.clientID,
			Action:      "run.dispatch",
			At:          time.Now().UTC(),
		}
		task.Context["write_attribution"] = attr.PrincipalID + ":" + attr.Action
		if title := cluster.SuggestStructuredTitle(body.Prompt, 48); title != "" {
			task.Context["structured_title"] = title
		}
	}
	mcpAgentID := body.PrincipalID
	if p.ID != "" {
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
		if s.Runs != nil {
			s.Runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: taskID, WorkspaceID: body.WorkspaceID, Status: cluster.RunFailed})
		}
	}
	if s.Queue == nil {
		failRun()
		return fiber.StatusServiceUnavailable, fiber.Map{"error": "scheduler not configured"}
	}
	// Registered first: a worker may take the run at once.
	if RunQueuedHook != nil {
		RunQueuedHook(runID, body.WorkspaceID, body.Prompt, strings.TrimPrefix(task.Prompt, body.Prompt))
	}
	if _, err := s.Queue.Enqueue(ctx, task); err != nil {
		failRun()
		if errors.Is(err, queue.ErrPrincipalSuspended) {
			return fiber.StatusForbidden, fiber.Map{"error": "principal_blocked", "detail": err.Error()}
		}
		return fiber.StatusInternalServerError, fiber.Map{"error": "enqueue failed"}
	}
	accepted = true
	metrics.Default.IncDispatch()
	return fiber.StatusAccepted, fiber.Map{
		"run_id":   runID,
		"task_id":  taskID,
		"status":   "QUEUED",
		"delivery": "webhook",
		"lane":     string(lane),
	}
}

// Cancel stops a live run that p can access, and every run below it. Cancelling
// a cancelled run again retries the runs below it that could not be reached.
func (s *RunService) Cancel(ctx context.Context, p auth.Principal, runID string) (int, fiber.Map) {
	if s.Runs == nil {
		return fiber.StatusServiceUnavailable, fiber.Map{"error": "run store not configured"}
	}
	// A route parameter points into a buffer the next request overwrites, and
	// the store keeps the ID.
	runID = strings.Clone(runID)
	rec, ok := s.Runs.Record(runID)
	if !ok {
		return fiber.StatusNotFound, fiber.Map{"error": "unknown run " + runID}
	}
	if !principalCanAccess(p, rec.WorkspaceID) {
		return fiber.StatusNotFound, fiber.Map{"error": "unknown run " + runID}
	}
	live := cluster.Stoppable(rec.Status)
	out := fiber.Map{
		"run_id":             runID,
		"status":             runStatusToSPA(rec.Status),
		"cancelled":          live,
		"already_terminal":   !live,
		"cancelled_by":       p.ID,
		"children_cancelled": []string{},
	}
	cascade := runCascade{runs: s.Runs, ledger: s.Ledger}
	if live {
		if err := emitRunCancel(ctx, rec.WorkspaceID, runID); err != nil {
			// The agent was not told to stop, so do not claim that it was.
			log.Printf("router: run.cancel for %s failed: %v", runID, err)
			return fiber.StatusServiceUnavailable, fiber.Map{"error": "cancel_not_delivered", "run_id": runID}
		}
		cascade.markCancelled(ctx, rec, p.ID)
		metrics.Default.IncIntervention(rec.WorkspaceID, rec.Lane, "cancel")
		out["status"] = "CANCELLED"
	} else if rec.Status != cluster.RunCancelled {
		return fiber.StatusOK, out // finished by itself; what it started goes on
	}
	stopped, err := cascade.stopBelow(ctx, runID, p.ID)
	if len(stopped) > 0 {
		out["children_cancelled"] = stopped
	}
	if err != nil {
		log.Printf("router: runs below %s not all cancelled: %v", runID, err)
		out["error"] = "child_cancel_not_delivered"
		return fiber.StatusServiceUnavailable, out
	}
	return fiber.StatusOK, out
}

// callerSession names a session of one caller. Nodes keep the history of a
// session in a file with this name, so what a caller sends must not choose the
// file, nor reach the session of someone else or of a factory.
func callerSession(workspaceID, principalID, id string) string {
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(workspaceID + "\x00" + principalID + "\x00" + id))
	return "call_" + hex.EncodeToString(sum[:])[:32]
}
