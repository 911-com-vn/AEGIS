package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

var (
	// DefaultOrchestrationTracker tracks active stage workers per work item (#27).
	DefaultOrchestrationTracker = NewOrchestrationTracker()
)

var (
	reOutputFence   = regexp.MustCompile("(?s)```aegis-output\\s*\\n(.*?)\\n```")
	reDecisionFence = regexp.MustCompile("(?s)```aegis-decision\\s*\\n(.*?)\\n```")
)

// ParseOutputEnvelope extracts the LAST valid aegis-output fenced JSON block.
func ParseOutputEnvelope(text string) (map[string]any, bool) {
	matches := reOutputFence.FindAllStringSubmatch(text, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		var m map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(matches[i][1])), &m) == nil {
			return m, true
		}
	}
	// The expression misses a block that is indented; the edges read it.
	return blueprint.LastBlock(text, blueprint.OutputBlockFence)
}

// ParseDecisionEnvelope extracts the LAST valid aegis-decision fenced JSON block.
func ParseDecisionEnvelope(text string) (map[string]any, bool) {
	matches := reDecisionFence.FindAllStringSubmatch(text, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		var m map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(matches[i][1])), &m) == nil {
			return m, true
		}
	}
	return nil, false
}

// ValidateDecisionEnvelope checks action/rule_index/to against ordered candidates (D11).
func ValidateDecisionEnvelope(env map[string]any, candidates []blueprint.Edge) (string, int, string, error) {
	action, _ := env["action"].(string)
	if action == "ask_human" {
		q, _ := env["question"].(string)
		if strings.TrimSpace(q) == "" {
			return action, -1, "", fmt.Errorf("%w: ask_human missing question", ErrInvalidForeman)
		}
		return action, -1, q, nil
	}
	if action != "advance" {
		return "", -1, "", fmt.Errorf("%w: invalid action %q", ErrInvalidForeman, action)
	}
	idx, ok := env["rule_index"].(float64)
	if !ok || idx < 0 || int(idx) >= len(candidates) {
		return "", -1, "", fmt.Errorf("%w: rule_index out of range", ErrInvalidForeman)
	}
	target, _ := env["to"].(string)
	i := int(idx)
	if target != candidates[i].Target {
		return "", -1, "", fmt.Errorf("%w: to %q does not match candidate[%d] %q", ErrInvalidForeman, target, i, candidates[i].Target)
	}
	return action, i, target, nil
}

func svcNewRunPair() (stageRunID, runID string, err error) {
	id, err := svcNewID("")
	if err != nil {
		return "", "", err
	}
	suffix := strings.TrimPrefix(id, "")
	return "stgr_" + suffix, "run_" + suffix, nil
}

func svcStageRunIDForRun(runID string) string {
	if strings.HasPrefix(runID, "run_") {
		return "stgr_" + strings.TrimPrefix(runID, "run_")
	}
	return ""
}

func svcStageTimeoutBlock(ctx context.Context, s *Service, wi *WorkItem, sr StageRun, reason string, actorID string) error {
	claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, "failed", "", nil, reason, reason)
	if err != nil {
		return err
	}
	if claimed == nil {
		return nil
	}
	s.svcCancelRun(ctx, wi.WorkspaceID, sr.RunID)
	wi.ActiveStageRunID = ""
	if err := s.svcTransition(ctx, wi, "", StateBlocked, reason, sr.Stage, "", "system", actorID, map[string]any{"stage_run_id": sr.ID}); err != nil {
		return err
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.failed", "system", actorID, sr.ID, "", "", map[string]any{
		"stage_run_id": sr.ID, "run_id": sr.RunID, "error_code": reason, "error_message": reason,
	})
	s.svcAudit(ctx, *wi, actorID, "work_item.transition", sr.RunID, "failed", "blocked="+reason)
	return nil
}

// svcCheckBudget returns true when dispatch must be blocked (limit exhausted or
// maxRunsPerTask cap reached).
func (s *Service) svcCheckBudget(ctx context.Context, wi WorkItem, snap definition.Snapshot) (string, error) {
	if s.cfg.Budget != nil && wi.BudgetLimitTenths > 0 && int64(s.cfg.Budget.Spent(wi.BudgetTaskID)) >= wi.BudgetLimitTenths {
		return "budget_exhausted", nil
	}
	maxRuns := svcMaxRuns(snap)
	if maxRuns > 0 {
		n, err := s.cfg.Store.StageRunCount(ctx, wi.ID)
		if err == nil && n >= maxRuns {
			return "runs_cap_exhausted", nil
		}
	}
	return "", nil
}

func svcMaxRuns(snap definition.Snapshot) int {
	tree, _ := definition.Parse(snap.Files)
	if tree == nil || tree.Factory.XAegis == nil {
		return 0
	}
	budget, ok := tree.Factory.XAegis["budget"].(map[string]any)
	if !ok {
		return 0
	}
	v, ok := budget["maxRunsPerTask"].(float64)
	if !ok || v <= 0 {
		return 0
	}
	return int(v)
}

func (s *Service) svcDispatch(ctx context.Context, wi *WorkItem, snap definition.Snapshot, stageName string, spec blueprint.StageSpec, kind, purpose, worker, subject, actorID string, attempt int) (*StageRun, string, error) {
	return s.svcDispatchBranch(ctx, wi, snap, stageName, spec, kind, purpose, worker, subject, actorID, attempt, "")
}

func (s *Service) svcDispatchBranch(ctx context.Context, wi *WorkItem, snap definition.Snapshot, stageName string, spec blueprint.StageSpec, kind, purpose, worker, subject, actorID string, attempt int, branchSlot string) (*StageRun, string, error) {
	if s.cfg.Enqueuer == nil {
		return nil, "dispatch_failed", fmt.Errorf("no enqueuer")
	}
	srID, runID, err := svcNewRunPair()
	if err != nil {
		return nil, "dispatch_failed", err
	}
	if repo, _ := wi.SourceRef["repo"].(string); repo != "" {
		if branch, _ := wi.SourceRef["branch"].(string); branch != "" {
			// Claimed per work item: its later runs share the branch.
			if cerr := s.cfg.Store.ClaimBranch(ctx, repo, branch, wi.ID); cerr != nil {
				return nil, "dispatch_failed", cerr
			}
		}
	}
	earlier, err := s.svcStageContextWithMode(ctx, *wi, spec.ContextMode)
	if err != nil {
		return nil, "dispatch_failed", err
	}
	spec.Prompt += earlier
	if s.cfg.Decisions != nil && kind == KindStage && wi.Source != "benchmark" && spec.ContextMode != "blind_review" {
		if d := s.cfg.Decisions(ctx, *wi); d != "" {
			spec.Prompt += "\n\n" + d
		}
	}
	mayAsk, err := s.svcMayAsk(ctx, *wi, kind, stageName)
	if err != nil {
		return nil, "dispatch_failed", err
	}
	prepared, prepErr := s.svcPrepare(ctx, *wi, snap, stageName, spec, kind, attempt, srID, runID, mayAsk)
	if prepErr != nil {
		return nil, "dispatch_failed", prepErr
	}
	runs, err := s.cfg.Store.ListStageRuns(ctx, wi.ID)
	if err != nil {
		return nil, "dispatch_failed", err
	}
	again := ""
	if branchSlot != "" {
		again = stageName
	}
	kept, lastRun := svcWorkspaceBase(runs, again)
	// Attempts go on in their own checkouts until the main one has changed.
	slotStart := stageName + ":" + lastRun
	scopePath := strings.Join(wi.CurrentScopeNames(), "/")
	sessionKey := fmt.Sprintf("%s|%s|%s", wi.ID, scopePath, worker)
	if branchSlot != "" {
		sessionKey = fmt.Sprintf("%s|%s|%s|%s|%s", wi.ID, scopePath, worker, branchSlot, slotStart)
		if prepared.SessionID != "" {
			// The resolver knows the worker only, and attempts must not share a session.
			sum := sha256.Sum256([]byte(prepared.SessionID + "|" + branchSlot + "|" + slotStart))
			prepared.SessionID = "sess_" + hex.EncodeToString(sum[:])[:24]
		}
	}
	if spec.ContextMode == "blind_review" {
		// F16-Δ12: blind review always runs in a fresh session per attempt.
		sessionKey = fmt.Sprintf("%s|%s|%s|%s", wi.ID, scopePath, worker, srID)
	}
	sr := StageRun{
		ID: srID, WorkItemID: wi.ID, Stage: stageName, Kind: kind, Purpose: purpose,
		Worker: worker, SubjectStageRunID: subject, Branch: branchSlot, Attempt: attempt, RunID: runID, TaskID: wi.BudgetTaskID,
		Lane: "slow", SessionKey: sessionKey, ContextMode: spec.ContextMode,
		PromptSHA256: prepared.PromptSHA256, CreatedAt: s.cfg.Now().UTC(),
	}
	taskCtx := map[string]any{
		"work_item_id": wi.ID, "stage_run_id": srID, "stage": stageName, "kind": kind,
		"model": prepared.Model, "profile": prepared.Profile,
		"worker_invocation_id": prepared.WorkerInvocationID,
	}
	if branchSlot != "" {
		taskCtx["branch_slot"] = branchSlot
		if subject != "" {
			taskCtx["tournament_parent_id"] = subject
		}
	}
	if spec.ContextMode != "" {
		taskCtx["context_mode"] = spec.ContextMode
	}
	tree, _ := definition.Parse(snap.Files)
	if workspace := svcWorkspace(*wi, tree, worker); workspace != nil {
		if branchSlot != "" {
			workspace["branch_slot"] = branchSlot
			workspace["slot_start"] = slotStart
		}
		if kept != nil {
			promote := map[string]any{"slot": kept.Branch, "id": kept.ID}
			if kind != KindStage {
				// A foreman turn may be on a node without the checkouts.
				promote["optional"] = true
			}
			workspace["promote"] = promote
		}
		taskCtx["workspace"] = workspace
	}
	if verifyCtx := BuildVerifyContext(spec, *wi); verifyCtx != nil {
		taskCtx["verify"] = verifyCtx
	}
	var resolvedMCP map[string]any
	if s.cfg.MCPResolver != nil {
		resolvedMCP = s.cfg.MCPResolver(ctx, prepared.Engine, worker, prepared.MCPServers)
	} else if len(prepared.MCPServers) > 0 {
		resolvedMCP = prepared.MCPServers
	}
	var mcpNames []string
	if len(resolvedMCP) > 0 {
		taskCtx["mcp_servers"] = resolvedMCP
		mcpNames = make([]string, 0, len(resolvedMCP))
		for k := range resolvedMCP {
			mcpNames = append(mcpNames, k)
		}
		sort.Strings(mcpNames)
	}
	if wi.Source == "benchmark" && !prepared.EgressBroker {
		if pURL, _ := wi.SourceRef["practice_db_url"].(string); pURL != "" {
			taskCtx["aegis_practice_db_url"] = pURL
			taskCtx["AEGIS_PRACTICE_DB_URL"] = pURL
		}
	}
	scopeRes := s.cfg.DecisionClient.ClassifyTaskScope(ctx, false, stageName, wi.Title, wi.Body)
	toolBudget := ResolveToolCallBudget(ToolBudgetInput{
		Profile:              prepared.Profile,
		Stage:                stageName,
		Scope:                scopeRes.Scope,
		ExplicitMaxToolCalls: extractExplicitMaxToolCalls(*wi),
	})
	promptWithBudget := prepared.Prompt + formatToolBudgetPromptNote(toolBudget)
	task := queue.DispatchTask{
		WorkspaceID: wi.WorkspaceID, PrincipalID: wi.CreatedBy, TaskID: wi.BudgetTaskID,
		TenantID: "tnt_default", RunID: runID, Lane: "slow", Prompt: promptWithBudget, Engine: prepared.Engine,
		SessionID: prepared.SessionID, Model: prepared.Model, ReasoningLevel: prepared.ReasoningLevel,
		Profile: prepared.Profile, RunnerLabels: prepared.RunnerLabels,
		Isolation: prepared.Isolation, EgressBroker: prepared.EgressBroker,
		WorkloadToken: prepared.WorkloadToken, WorkerInvocationID: prepared.WorkerInvocationID,
		MaxToolCalls: toolBudget.MaxToolCalls,
		Context: taskCtx,
	}
	// Recorded first and sent after the commit (see svcSend), so an agent never
	// runs for work the database does not know about.
	now := s.cfg.Now().UTC()
	sr.State, sr.StartedAt = "queued", &now
	if err := s.cfg.Store.CreateStageRun(ctx, sr); err != nil {
		return nil, "dispatch_failed", err
	}
	if s.cfg.RunRecorder != nil {
		preview := strings.TrimSpace(fmt.Sprintf("[%s] %s", stageName, wi.Title))
		if len(preview) > 140 {
			preview = preview[:140]
		}
		s.cfg.RunRecorder(sr.RunID, wi.BudgetTaskID, wi.WorkspaceID, sr.Lane, preview, wi.CreatedBy)
	}
	if linker, ok := s.cfg.Resolver.(interface {
		LinkStageRun(ctx context.Context, runID, stageRunID string) error
	}); ok {
		_ = linker.LinkStageRun(ctx, sr.RunID, sr.ID)
	}
	DefaultOrchestrationTracker.Record(wi.ID, sr.ID, "running", now)
	if purpose != PurposeTournamentAttempt {
		wi.ActiveStageRunID = sr.ID
	}
	// A foreman turn judges the current stage; it does not replace it.
	if kind == KindStage {
		wi.CurrentStage = stageName
	}
	wi.State = StateRunning
	wi.UpdatedAt = now
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return nil, "dispatch_failed", err
	}
	if kind == KindStage {
		evPayload := map[string]any{
			"stage_run_id": sr.ID, "stage": stageName, "worker": worker, "run_id": runID, "attempt": attempt,
		}
		if len(mcpNames) > 0 {
			evPayload["mcp_server_names"] = mcpNames
		}
		if _, err := s.svcAppendEvent(ctx, wi.ID, "stage.started", "foreman", "system:foreman", sr.ID, "", "", evPayload); err != nil {
			return nil, "dispatch_failed", err
		}
	}
	auditDetail := "kind=" + kind
	if len(mcpNames) > 0 {
		auditDetail += ",mcp=" + strings.Join(mcpNames, "|")
	}
	s.svcAudit(ctx, *wi, actorID, "stage.started", runID, "ok", auditDetail)
	var sameSession []StageRun
	if s.cfg.SessionHistory != nil && task.SessionID != "" && spec.ContextMode != "blind_review" {
		for _, r := range runs {
			if r.SessionKey == sessionKey {
				sameSession = append(sameSession, r)
			}
		}
	}
	workspaceID := wi.WorkspaceID
	afterCommit(ctx, func(ctx context.Context) {
		if n := len(sameSession); n > 0 {
			taskCtx["session_last_run"] = sameSession[n-1].RunID
			if history := s.cfg.SessionHistory(ctx, workspaceID, sameSession); history != "" {
				taskCtx["session_replay"] = history
			}
		}
		s.svcSend(ctx, sr, task)
	})
	return &sr, "", nil
}

// svcPrepare uses the F17 WorkerResolver seam when present, otherwise falls
// back to the worker body + x-aegis engine/model in the pinned snapshot.
func (s *Service) svcPrepare(ctx context.Context, wi WorkItem, snap definition.Snapshot, stageName string, spec blueprint.StageSpec, kind string, attempt int, stageRunID, runID string, mayAsk bool) (PreparedInvocation, error) {
	// Added to the stage prompt so that both the resolver and the fallback send it.
	harnessVerifyNoted := false
	for _, e := range spec.To {
		if e.If != nil {
			if IsTrustedVerifyOutputKey(e.If.Output) {
				if !harnessVerifyNoted {
					spec.Prompt = strings.TrimRight(spec.Prompt, "\n") +
						"\nHarness verification runs independently after your turn; outputs.verify.* are computed by the system and cannot be self-reported." +
						"\nRun only targeted tests for the directories you modify (do not run scripts/self-verify.sh go when no Go files changed)." +
						"\nIn test fixtures, never write literal credential-shaped tokens (e.g. ghp_..., sk-..., AKIA...); use synthetic markers (e.g. FAKE_SECRET_MARKER_...) or dynamic concatenation so publisher DLP does not reject the diff."
					harnessVerifyNoted = true
				}
				continue
			}
			// The next stage is chosen from these keys, with the stated types.
			spec.Prompt = strings.TrimRight(spec.Prompt, "\n") +
				fmt.Sprintf("\nAlways report outputs.%s (%s).", e.If.Output, conditionType(*e.If))
		}
	}
	stageCtx := map[string]any{
		"work_item_id": wi.ID,
		"stage":        stageName,
		"stage_run_id": stageRunID,
		"run_id":       runID,
		"scope_path":   strings.Join(wi.CurrentScopeNames(), "/"),
		"context_mode": spec.ContextMode,
		"may_ask":      mayAsk,
	}
	if s.cfg.StageTimeout > 0 {
		stageCtx["stage_timeout_minutes"] = int(s.cfg.StageTimeout.Minutes())
	}
	entryLimit := maxStageEntries
	if spec.MaxEntries > 0 && spec.MaxEntries < entryLimit {
		entryLimit = spec.MaxEntries
	}
	stageCtx["max_entries"] = entryLimit
	// Lessons come first: the block is cut at its end.
	var known []string
	if s.cfg.Lessons != nil && stageRunID != "" && wi.Source != "benchmark" {
		if l := strings.TrimSpace(s.cfg.Lessons(ctx, wi, stageRunID, BuildVerifyContext(spec, wi) != nil)); l != "" {
			known = append(known, l)
		}
	}
	if s.cfg.Memory != nil && wi.Source != "benchmark" {
		if m := strings.TrimSpace(s.cfg.Memory(ctx, wi, spec.ContextMode == "blind_review")); m != "" {
			known = append(known, m)
		}
	}
	// A benchmark task may take the knowledge away (AG-20).
	if s.cfg.Grounding != nil && !knowledgeWithheld(wi) {
		q := strings.TrimSpace(wi.Title + "\n" + spec.Prompt)
		if len(q) > 2000 {
			q = strings.ToValidUTF8(q[:2000], "")
		}
		if g := strings.TrimSpace(s.cfg.Grounding(ctx, wi.WorkspaceID, q)); g != "" {
			known = append(known, g)
		}
	}
	if s.cfg.Documents != nil && wi.Source != "benchmark" {
		// First: what is cut when grounding is too long is at the end.
		if d := strings.TrimSpace(s.cfg.Documents(ctx, wi.WorkspaceID, wi.Title+"\n"+wi.Body)); d != "" {
			known = append([]string{d}, known...)
		}
	}
	if len(known) > 0 {
		stageCtx["grounding"] = strings.Join(known, "\n---\n")
	}
	playbooks := ""
	if s.cfg.Playbooks != nil && wi.Source != "benchmark" {
		playbooks = s.cfg.Playbooks(ctx, wi)
		stageCtx["playbooks"] = playbooks
	}
	if s.cfg.Resolver != nil {
		prep, err := s.cfg.Resolver.Prepare(ctx, StageRequest{
			WorkItem: wi, Snapshot: snap, StageName: stageName, StageSpec: spec,
			Attempt: attempt, TaskClass: spec.TaskClass,
			Context:    stageCtx,
			StageRunID: stageRunID, RunID: runID, ModelHint: svcBenchmarkModel(wi, spec.Worker), Kind: kind,
		})
		if err != nil {
			return PreparedInvocation{}, err // fail-closed: never enqueue on resolver error
		}
		if prep.PromptSHA256 == "" {
			sum := sha256.Sum256([]byte(prep.Prompt))
			prep.PromptSHA256 = hex.EncodeToString(sum[:])
		}
		return prep, nil
	}
	var b strings.Builder
	tree, _ := definition.Parse(snap.Files)
	if tree != nil {
		if w, ok := tree.Workers[spec.Worker]; ok {
			b.WriteString(w.Body)
			b.WriteString("\n\n")
		} else if w, ok := tree.Workers["foreman"]; ok {
			b.WriteString(w.Body)
			b.WriteString("\n\n")
		}
	}
	b.WriteString("Work item: ")
	b.WriteString(wi.Title)
	b.WriteString("\n")
	b.WriteString(wi.Body)
	b.WriteString("\n\nStage: ")
	b.WriteString(stageName)
	b.WriteString("\nStage prompt:\n")
	b.WriteString(spec.Prompt)
	if len(spec.Inputs) > 0 {
		b.WriteString("\nInputs: ")
		b.WriteString(strings.Join(spec.Inputs, ", "))
	}
	if len(spec.Outputs) > 0 {
		b.WriteString("\nExpected outputs: ")
		b.WriteString(strings.Join(spec.Outputs, ", "))
	}
	if playbooks != "" {
		b.WriteString("\n\n" + playbooks)
	}
	b.WriteString("\n\n" + blueprint.UntrustedInputRule)
	if mayAsk {
		b.WriteString("\n\n" + blueprint.NeedsInputRule)
	}
	b.WriteString("\n\nRespond with a fenced ```aegis-output JSON block: {\"summary\":\"...\",\"outputs\":{},\"pr_url\":\"?\",\"branch\":\"?\"}")
	prompt := b.String()
	sum := sha256.Sum256([]byte(prompt))
	return PreparedInvocation{Prompt: prompt, PromptSHA256: hex.EncodeToString(sum[:])}, nil
}

// svcBenchmarkModel is the model a benchmark configuration pins for a worker.
// Only the gateway creates source=benchmark items.
func svcBenchmarkModel(wi WorkItem, worker string) string {
	if wi.Source != "benchmark" {
		return ""
	}
	models, _ := wi.SourceRef["models"].(map[string]any)
	model, _ := models[worker].(string)
	return model
}

func conditionType(c blueprint.Condition) string {
	switch c.Equals.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	}
	return "number"
}

// knowledgeWithheld reports whether a benchmark task made the knowledge of the
// workspace unavailable (eval.TaskEvalHarness, which this package cannot import).
func knowledgeWithheld(wi WorkItem) bool {
	b, err := json.Marshal(wi.SourceRef["harness"])
	if err != nil || wi.Source != "benchmark" {
		return false
	}
	var h struct {
		InjectFaults []struct {
			Kind string `json:"kind"`
		} `json:"inject_faults"`
	}
	if json.Unmarshal(b, &h) != nil {
		return false
	}
	for _, f := range h.InjectFaults {
		if f.Kind == "search_unavailable" {
			return true
		}
	}
	return false
}
