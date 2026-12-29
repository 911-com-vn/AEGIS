package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

const (
	// mcpMaxRunsPerTask is max_runs_per_task (arch 10.5).
	mcpMaxRunsPerTask = 20
	// mcpMaxDepth is max_depth (arch 10.5). A root run has depth 0.
	mcpMaxDepth = 3
	// mcpAwaitMax is both the default and the longest wait (arch 10.2).
	mcpAwaitMax = 10 * time.Minute
	// mcpSummaryMaxRunes keeps a result well under ToolOutputMaxChars, so the
	// cap never cuts off the closing untrusted-output marker.
	mcpSummaryMaxRunes = 4000
	mcpListMax         = 50
)

// mcpAwaitRecheck is how often a waiting call re-reads the run store, for
// status changes that publish no event (a cancel, another gateway).
var mcpAwaitRecheck = 5 * time.Second

// mcpToolError is a tool failure with its own HTTP status and body.
type mcpToolError struct {
	status int
	body   fiber.Map
}

func (e *mcpToolError) Error() string { return fmt.Sprint(e.body["error"]) }

func mcpFail(status int, msg string) error {
	return &mcpToolError{status: status, body: fiber.Map{"error": msg}}
}

// RunTools backs the core MCP run tools.
type RunTools struct {
	Service *RunService
	Hub     *stream.Hub
	Cycles  budget.CycleDetector
}

// RegisterRunMCPTools adds aegis_dispatch, aegis_await, aegis_cancel,
// aegis_get_run and aegis_list_runs. Without a run store every call answers
// 503 rather than a made-up result.
//
// aegis_approve, aegis_delegate and aegis_suspend are deliberately absent:
// those decisions belong to humans, over REST (arch 10.1, S11).
func RegisterRunMCPTools(reg *MCPRegistry, t RunTools) {
	add := func(name, desc, schema string, h func(context.Context, auth.Principal, json.RawMessage) (any, error)) {
		reg.Register(MCPTool{Name: name, Description: desc, InputSchema: rawSchema(schema)},
			func(ctx context.Context, args json.RawMessage) (any, error) {
				p, ok := auth.PrincipalFromContext(ctx)
				if !ok || p.ID == "" {
					return nil, errMCPNotFound
				}
				if t.Service == nil || t.Service.Runs == nil {
					return nil, mcpFail(fiber.StatusServiceUnavailable, "run store not configured")
				}
				return h(ctx, p, args)
			}, false)
	}
	add("aegis_dispatch", "Start a run and return its run_id at once. Use aegis_await to wait for the result.",
		`{"type":"object","properties":{`+
			`"prompt":{"type":"string"},`+
			`"workspace_id":{"type":"string","description":"Defaults to your first workspace"},`+
			`"parent_run_id":{"type":"string","description":"A run whose task and budget the new run joins. Inside a run this is always your own run; leave it out"},`+
			`"engine":{"type":"string"},"model":{"type":"string"},"reasoning_level":{"type":"string"},"profile":{"type":"string"},`+
			`"budget_usd":{"type":"number","description":"Spend ceiling of a new task; a task that has one keeps it"},`+
			`"idempotency_key":{"type":"string","description":"Repeating a call with the same key returns the first run"}},"required":["prompt"]}`,
		t.dispatch)
	add("aegis_await", "Wait until a run ends and return its result. If timeout_ms passes first, status is still_running.",
		`{"type":"object","properties":{"run_id":{"type":"string"},"timeout_ms":{"type":"integer","minimum":0,"maximum":600000,"default":600000}},"required":["run_id"]}`,
		t.await)
	add("aegis_cancel", "Stop a run. Agents can stop only runs they started, directly or through one of those runs.",
		`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`,
		t.cancel)
	add("aegis_get_run", "Get a run's status, and its result once it has ended",
		`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`,
		t.getRun)
	add("aegis_list_runs", "List runs you can access, newest first",
		`{"type":"object","properties":{"workspace_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50,"default":20},"offset":{"type":"integer","minimum":0}}}`,
		t.listRuns)
}

func mcpArgs(raw json.RawMessage, into any) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return mcpFail(fiber.StatusBadRequest, "invalid arguments: "+err.Error())
	}
	return nil
}

func (t RunTools) dispatch(ctx context.Context, p auth.Principal, raw json.RawMessage) (any, error) {
	var a struct {
		Prompt         string  `json:"prompt"`
		WorkspaceID    string  `json:"workspace_id"`
		ParentRunID    string  `json:"parent_run_id"`
		Engine         string  `json:"engine"`
		Model          string  `json:"model"`
		ReasoningLevel string  `json:"reasoning_level"`
		Profile        string  `json:"profile"`
		BudgetUSD      float64 `json:"budget_usd"`
		IdempotencyKey string  `json:"idempotency_key"`
	}
	if err := mcpArgs(raw, &a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return nil, mcpFail(fiber.StatusBadRequest, "prompt is required")
	}
	if a.BudgetUSD < 0 {
		return nil, mcpFail(fiber.StatusBadRequest, "budget_usd must not be negative")
	}
	// The same default as the policy gate, so the run starts in the workspace
	// the approver saw.
	if a.WorkspaceID == "" && len(p.Workspaces) > 0 {
		a.WorkspaceID = p.Workspaces[0]
	}
	if a.WorkspaceID == "" {
		a.WorkspaceID = defaultWorkspaceID
	}
	// Keys are per caller: another member's key must not return their run.
	key, replay := "mcp:"+newULID(), false
	if k := strings.TrimSpace(a.IdempotencyKey); k != "" {
		key = "mcp:" + p.ID + ":" + k
		if t.Service.Idem != nil {
			_, replay = t.Service.Idem.Get(a.WorkspaceID, key)
		}
	}

	// An agent inside a run cannot choose its parent: that would let it leave
	// the limits of its own task.
	if p.RunID != "" {
		if a.ParentRunID != "" && a.ParentRunID != p.RunID {
			return nil, mcpFail(fiber.StatusForbidden, "parent_run_id must be your own run")
		}
		a.ParentRunID = p.RunID
	}
	taskID := ""
	if a.ParentRunID != "" {
		line, ok := cluster.Lineage(t.Service.Runs, a.ParentRunID)
		if !ok || !principalCanAccess(p, line[0].WorkspaceID) {
			return nil, errMCPNotFound
		}
		parent := line[0]
		if parent.WorkspaceID != a.WorkspaceID {
			return nil, mcpFail(fiber.StatusBadRequest, "workspace_id must be the parent run's workspace")
		}
		if parent.TaskID == "" {
			return nil, mcpFail(fiber.StatusConflict, "the parent run has no task to join")
		}
		taskID = parent.TaskID
		// A replay starts nothing, so it is not another turn of a loop.
		if !replay {
			if len(line) > mcpMaxDepth {
				return nil, &mcpToolError{status: fiber.StatusConflict,
					body: fiber.Map{"error": "delegation_rejected", "reason": "depth", "task_id": taskID}}
			}
			if err := t.checkTaskLimits(ctx, taskID, a.Engine, a.Prompt); err != nil {
				return nil, err
			}
		}
	}

	status, body := t.Service.Dispatch(ctx, p, RunRequest{
		WorkspaceID: a.WorkspaceID, PrincipalID: p.ID, Prompt: a.Prompt, Profile: a.Profile,
		IdempotencyKey: key, TaskID: taskID, BudgetUSD: a.BudgetUSD,
		Engine: a.Engine, Model: a.Model, ReasoningLevel: a.ReasoningLevel,
		parentRunID: a.ParentRunID,
	})
	if status >= 300 {
		return nil, &mcpToolError{status: status, body: body}
	}
	out := fiber.Map{"run_id": body["run_id"], "workspace_id": a.WorkspaceID, "status": "queued"}
	if status == fiber.StatusOK {
		out["idempotent_replay"] = true
		if rec, ok := t.Service.Runs.Record(fmt.Sprint(body["run_id"])); ok {
			out["task_id"], out["status"] = rec.TaskID, mcpRunStatus(rec.Status)
		}
		return out, nil
	}
	out["task_id"] = body["task_id"]
	// REST requests are audited by the /api/v1 group; this route is not in it.
	if t.Service.Ledger != nil {
		if _, err := t.Service.Ledger.Append(ctx, audit.Event{
			OccurredAt: time.Now().UTC(), WorkspaceID: a.WorkspaceID, TaskID: fmt.Sprint(body["task_id"]),
			RunID: fmt.Sprint(body["run_id"]), PrincipalID: p.ID, Action: "run.dispatch", Outcome: "ok",
		}); err != nil {
			log.Printf("router: audit of run.dispatch %v failed: %v", body["run_id"], err)
		}
	}
	return out, nil
}

// checkTaskLimits stops an agent that keeps adding runs to one task (arch 10.5).
func (t RunTools) checkTaskLimits(ctx context.Context, taskID, engine, prompt string) error {
	recs, err := t.Service.Runs.ListByTask(taskID)
	if err != nil {
		return mcpFail(fiber.StatusServiceUnavailable, "run store unavailable")
	}
	reject := func(reason string) error {
		return &mcpToolError{status: fiber.StatusTooManyRequests,
			body: fiber.Map{"error": "delegation_rejected", "reason": reason, "task_id": taskID}}
	}
	if len(recs) >= mcpMaxRunsPerTask {
		return reject("max_runs_per_task")
	}
	if b := t.Service.Budget; b != nil {
		if limit := b.Limit(taskID); limit > 0 && b.Spent(taskID) >= limit {
			return reject("budget")
		}
	}
	if t.Cycles != nil {
		err := t.Cycles.Register(ctx, budget.Fingerprint{Engine: engine, TaskID: taskID}, prompt)
		if errors.Is(err, budget.ErrCycleDetected) {
			return &mcpToolError{status: fiber.StatusConflict,
				body: fiber.Map{"error": "delegation_rejected", "reason": "cycle", "task_id": taskID}}
		}
		if err != nil {
			return mcpFail(fiber.StatusServiceUnavailable, "cycle check unavailable")
		}
	}
	return nil
}

// record finds a run p can access. One it cannot access looks unknown.
func (t RunTools) record(p auth.Principal, runID string) (cluster.RunRecord, error) {
	rec, ok := t.Service.Runs.Record(runID)
	if !ok || !principalCanAccess(p, rec.WorkspaceID) {
		return cluster.RunRecord{}, errMCPNotFound
	}
	return rec, nil
}

// AwaitRun waits until runID reaches a terminal status or wait expires.
// Returns (record, stillRunning, err). Callers must have already validated
// workspace access if desired; AwaitRun re-checks access on every poll so a
// missing or foreign run returns errMCPNotFound.
func AwaitRun(ctx context.Context, runs cluster.RunStore, hub *stream.Hub, p auth.Principal, runID string, wait time.Duration) (cluster.RunRecord, bool, error) {
	if runs == nil {
		return cluster.RunRecord{}, false, mcpFail(fiber.StatusServiceUnavailable, "run store not configured")
	}
	readRec := func() (cluster.RunRecord, error) {
		rec, ok := runs.Record(runID)
		if !ok || !principalCanAccess(p, rec.WorkspaceID) {
			return cluster.RunRecord{}, errMCPNotFound
		}
		return rec, nil
	}
	rec, err := readRec()
	if err != nil {
		return cluster.RunRecord{}, false, err
	}
	if wait < 0 {
		return cluster.RunRecord{}, false, mcpFail(fiber.StatusBadRequest, "timeout_ms must not be negative")
	}
	if wait > mcpAwaitMax {
		wait = mcpAwaitMax
	}
	var events <-chan stream.Event
	if hub != nil && !cluster.Terminal(rec.Status) {
		ch, stop := hub.Subscribe(runID, "", 0)
		defer stop()
		events = ch
	}
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	recheck := time.NewTicker(mcpAwaitRecheck)
	defer recheck.Stop()
	for {
		// Read after subscribing, so an end in between is not missed.
		if rec, err = readRec(); err != nil {
			return cluster.RunRecord{}, false, err
		}
		if cluster.Terminal(rec.Status) {
			return rec, false, nil
		}
		for look := false; !look; {
			select {
			case <-ctx.Done(): // the gateway is shutting down
				return rec, true, nil
			case <-timeout.C:
				return rec, true, nil
			case <-recheck.C:
				look = true
			case ev, ok := <-events:
				if !ok {
					events = nil
				}
				look = !ok || endsRun(ev.Type)
			}
		}
	}
}

// awaitTimeout caps ms before converting it, so a huge value cannot overflow.
func awaitTimeout(ms int64) time.Duration {
	return time.Duration(min(ms, mcpAwaitMax.Milliseconds())) * time.Millisecond
}

func (t RunTools) await(ctx context.Context, p auth.Principal, raw json.RawMessage) (any, error) {
	var a struct {
		RunID     string `json:"run_id"`
		TimeoutMS *int64 `json:"timeout_ms"`
	}
	if err := mcpArgs(raw, &a); err != nil {
		return nil, err
	}
	if p.RunID == a.RunID {
		return nil, mcpFail(fiber.StatusBadRequest, "a run cannot wait for itself")
	}
	wait := mcpAwaitMax
	if a.TimeoutMS != nil {
		if *a.TimeoutMS < 0 {
			return nil, mcpFail(fiber.StatusBadRequest, "timeout_ms must not be negative")
		}
		if ms := *a.TimeoutMS; ms < mcpAwaitMax.Milliseconds() {
			wait = time.Duration(ms) * time.Millisecond
		}
	}
	rec, waiting, err := AwaitRun(ctx, t.Service.Runs, t.Hub, p, a.RunID, wait)
	if err != nil {
		return nil, err
	}
	if waiting {
		return stillRunning(rec), nil
	}
	return t.result(rec), nil
}

func stillRunning(rec cluster.RunRecord) fiber.Map {
	return fiber.Map{"run_id": rec.RunID, "task_id": rec.TaskID, "status": "still_running"}
}

// endsRun reports whether an event may mean the run is over. A collapsed
// marker stands for events this subscriber never saw.
func endsRun(typ string) bool {
	switch strings.ToLower(strings.TrimPrefix(typ, "run.")) {
	case "completed", "finished", "failed", "cancelled", "orphaned", "output.collapsed":
		return true
	}
	return false
}

func (t RunTools) cancel(ctx context.Context, p auth.Principal, raw json.RawMessage) (any, error) {
	var a struct {
		RunID string `json:"run_id"`
	}
	if err := mcpArgs(raw, &a); err != nil {
		return nil, err
	}
	rec, err := t.record(p, a.RunID)
	if err != nil {
		return nil, err
	}
	if !t.mayCancel(p, rec) {
		return nil, mcpFail(fiber.StatusForbidden, "not_your_run")
	}
	status, body := t.Service.Cancel(ctx, p, a.RunID)
	if status >= 300 {
		return nil, &mcpToolError{status: status, body: body}
	}
	if rec, err = t.record(p, a.RunID); err != nil {
		return nil, err
	}
	return fiber.Map{"run_id": rec.RunID, "status": mcpRunStatus(rec.Status),
		"cancelled": body["cancelled"], "already_terminal": body["already_terminal"],
		"children_cancelled": body["children_cancelled"]}, nil
}

// mayCancel: an agent inside a run may stop only what descends from that run.
// Runs of one tree share a principal, so StartedBy alone would let it stop its
// siblings.
func (t RunTools) mayCancel(p auth.Principal, rec cluster.RunRecord) bool {
	if p.RunID == "" {
		return p.Kind == auth.KindHuman || rec.StartedBy == p.ID
	}
	line, _ := cluster.Lineage(t.Service.Runs, rec.RunID)
	return len(line) > 1 && slices.ContainsFunc(line[1:], func(r cluster.RunRecord) bool { return r.RunID == p.RunID })
}

func (t RunTools) getRun(_ context.Context, p auth.Principal, raw json.RawMessage) (any, error) {
	var a struct {
		RunID string `json:"run_id"`
	}
	if err := mcpArgs(raw, &a); err != nil {
		return nil, err
	}
	rec, err := t.record(p, a.RunID)
	if err != nil {
		return nil, err
	}
	out := mcpRunSummary(rec)
	if cluster.Terminal(rec.Status) {
		for k, v := range t.result(rec) {
			out[k] = v
		}
	}
	return out, nil
}

func (t RunTools) listRuns(_ context.Context, p auth.Principal, raw json.RawMessage) (any, error) {
	var a struct {
		WorkspaceID string `json:"workspace_id"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := mcpArgs(raw, &a); err != nil {
		return nil, err
	}
	if a.Limit <= 0 {
		a.Limit = 20
	}
	if a.Limit > mcpListMax {
		a.Limit = mcpListMax
	}
	all, err := t.Service.Runs.ListAll()
	if err != nil {
		log.Printf("router: aegis_list_runs failed: %v", err)
		return nil, mcpFail(fiber.StatusServiceUnavailable, "run store unavailable")
	}
	visible := make([]cluster.RunRecord, 0, len(all))
	for _, rec := range all {
		if principalCanAccess(p, rec.WorkspaceID) && (a.WorkspaceID == "" || rec.WorkspaceID == a.WorkspaceID) {
			visible = append(visible, rec)
		}
	}
	page := cluster.PageRunRecords(visible, a.Offset, a.Limit)
	items := make([]fiber.Map, 0, len(page.Items))
	for _, rec := range page.Items {
		items = append(items, mcpRunSummary(rec))
	}
	out := fiber.Map{"items": items, "total": page.Total}
	if next := page.Offset + len(items); next < page.Total {
		out["next_offset"] = next
	}
	return out, nil
}

func mcpRunSummary(rec cluster.RunRecord) fiber.Map {
	return fiber.Map{
		"run_id": rec.RunID, "task_id": rec.TaskID, "workspace_id": rec.WorkspaceID,
		"status": mcpRunStatus(rec.Status), "started_by": rec.StartedBy,
		"parent_run_id":  rec.ParentRunID,
		"prompt_preview": strings.ToValidUTF8(rec.PromptPreview, ""),
		"created_at":     rec.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// mcpRunStatus is the status vocabulary of RunResult (arch 10.3).
func mcpRunStatus(s string) string {
	if s == cluster.RunCompleted {
		return "succeeded"
	}
	return strings.ToLower(s)
}

// result builds the RunResult of an ended run. The agent's answer comes from
// the events that are still kept (internal/stream); it is not stored for good, so
// some minutes after the end summary_available is false.
func (t RunTools) result(rec cluster.RunRecord) fiber.Map {
	out := fiber.Map{
		"run_id": rec.RunID, "task_id": rec.TaskID, "status": mcpRunStatus(rec.Status),
		"content_trust": "untrusted", "summary_available": false,
	}
	if rec.Status == cluster.RunOrphaned {
		out["note"] = "the node running this went offline; the run may still finish if it returns"
	}
	if t.Hub == nil {
		return out
	}
	o := readRunOutput(t.Hub.Retained(rec.RunID))
	if o.answer != "" {
		text, cut := lastRunes(o.answer, mcpSummaryMaxRunes)
		out["summary"], out["summary_available"] = text, true
		if cut {
			out["summary_truncated"] = true
		}
	}
	if o.err != "" {
		out["error"], _ = lastRunes(o.err, 1000)
	}
	if o.costUSD > 0 {
		out["cost_usd"] = o.costUSD
	}
	return out
}

type runOutput struct {
	answer, err string
	costUSD     float64
}

// readRunOutput finds the agent's answer: the final result if the engine
// reports one, else its last message, else the streamed text, else raw output.
func readRunOutput(events []stream.Event) runOutput {
	var out runOutput
	var result, message string
	var deltas, lines strings.Builder
	for _, ev := range events {
		var e struct {
			ResultText string          `json:"result_text"`
			Error      json.RawMessage `json:"error"`
			CostUSD    float64         `json:"cost_usd"`
			Text       string          `json:"text"`
			Delta      string          `json:"delta"`
			Line       string          `json:"line"`
			Messages   []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		// A field of an unexpected shape must not hide the others.
		var shape *json.UnmarshalTypeError
		if err := json.Unmarshal(ev.Data, &e); err != nil && !errors.As(err, &shape) {
			continue
		}
		if e.ResultText != "" {
			result = e.ResultText
		}
		var msg string
		if json.Unmarshal(e.Error, &msg) == nil && msg != "" {
			out.err = msg
		}
		if e.CostUSD > 0 {
			out.costUSD = e.CostUSD
		}
		for _, m := range e.Messages {
			if s, ok := m.Content.(string); ok && m.Role == "assistant" && strings.TrimSpace(s) != "" {
				message = s
			}
		}
		switch strings.TrimPrefix(ev.Type, "run.") {
		case "output.delta", "output.chunk":
			deltas.WriteString(e.Text + e.Delta)
		case "stdout":
			if e.Line != "" {
				lines.WriteString(e.Line + "\n")
			}
		}
	}
	for _, s := range []string{result, message, deltas.String(), lines.String()} {
		if s = strings.TrimSpace(s); s != "" {
			out.answer = s
			break
		}
	}
	return out
}

// lastRunes keeps the end of s, where an agent's conclusion is.
func lastRunes(s string, n int) (string, bool) {
	s = strings.ToValidUTF8(s, "")
	over := utf8.RuneCountInString(s) - n
	if over <= 0 {
		return s, false
	}
	return string([]rune(s)[over:]), true
}
