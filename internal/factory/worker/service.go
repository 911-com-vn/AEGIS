package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func newWorkerID(prefix string) (string, error) { return newWorkerULID(prefix) }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) maxPromptTokens() int {
	if s.MaxPromptTokens > 0 {
		return s.MaxPromptTokens
	}
	return 12000
}

// SnapshotSHA256 is the canonical digest of {effective,instructions,skills},
// shared with PostgresStore's snapshot_sha256 check (§4(c)).
func SnapshotSHA256(eff EffectiveConfig, instructions string, skills []Skill) string {
	d, _ := SnapshotDigest(eff, instructions, skills)
	return d
}

// EnsureSnapshots creates immutable snapshots for the foreman plus all workers
// referenced by the blueprint in one pinned definition snapshot (§4).
func (s *Service) EnsureSnapshots(ctx context.Context, workItemID, factoryID, definitionID string) error {
	if s.Definitions == nil || s.Store == nil {
		return nil
	}
	snap, err := s.Definitions.Snapshot(ctx, definitionID)
	if err != nil {
		return err
	}
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		return err
	}
	names := map[string]bool{"foreman": true}
	for name := range workers {
		names[name] = true
	}
	for name := range names {
		if err := s.EnsureSnapshot(ctx, workItemID, factoryID, definitionID, name); err != nil {
			return err
		}
	}
	return nil
}

// EnsureSnapshot resolves one worker from its pinned definition snapshot.
func (s *Service) EnsureSnapshot(ctx context.Context, workItemID, factoryID, definitionID, workerName string) error {
	if s.Store == nil || s.Definitions == nil {
		return nil
	}
	if _, err := s.Store.GetSnapshot(ctx, workItemID, workerName); err == nil {
		return nil
	}
	snap, err := s.Definitions.Snapshot(ctx, definitionID)
	if err != nil {
		return err
	}
	id, err := newWorkerID("wsnap_")
	if err != nil {
		return err
	}
	ws, err := BuildSnapshot(id, workItemID, factoryID, snap, workerName)
	if err != nil {
		return err
	}
	if err := applySecurityFloor(&ws, snap, s.WorkspaceMode); err != nil {
		return err
	}
	_, err = s.Store.UpsertSnapshot(ctx, ws)
	return err
}

// BuildSnapshot constructs an immutable worker snapshot from a pinned F15 snapshot.
func BuildSnapshot(id, workItemID, factoryID string, snap definition.Snapshot, workerName string) (WorkerSnapshot, error) {
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	rw, ok := workers[workerName]
	if !ok || rw.Effective.WorkerName == "" {
		return WorkerSnapshot{}, &RuntimeError{Code: ErrWorkerUnknown, Message: "worker " + workerName + " not in definition snapshot"}
	}
	visible, _, err := DiscoverSkills(snap, workerName, "", "", "")
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if visible == nil {
		visible = []Skill{}
	}
	eff := rw.Effective
	if eff.WorkerName == "" {
		eff.WorkerName = workerName
	}
	return WorkerSnapshot{
		ID: id, WorkItemID: workItemID, FactoryID: factoryID, DefinitionID: snap.ID,
		WorkerName: workerName, WorkerRole: eff.WorkerRole, Engine: eff.Engine,
		Model: eff.Model, Profile: eff.Profile, Router: eff.Router,
		SnapshotSHA256: SnapshotSHA256(eff, rw.Instructions, visible),
		Effective:      eff, Instructions: rw.Instructions, Skills: visible,
		CreatedAt: time.Now().UTC(),
	}, nil
}

// readonlyCapable mirrors node-daemon/executors/engine_matrix.mjs capabilities (R11).
func readonlyCapable(engine string) bool {
	return engine == EngineClaude || engine == EngineCodex
}

// chatOnly reports whether an engine only answers with text: it cannot read,
// run or change anything.
func chatOnly(engine string) bool { return engine == EngineDeepSeek }

const noToolsNotice = "You have no tools in this session: you cannot read, run or change any file. " +
	"Do not say that you did; state what you would need instead."

// routed is the worker of a stage with its final engine and model.
type routed struct {
	workerName string
	snap       definition.Snapshot
	ws         WorkerSnapshot
	eff        EffectiveConfig
	decision   *RouterDecision
}

// EngineFor implements workitem.EngineResolver.
func (s *Service) EngineFor(ctx context.Context, req workitem.StageRequest) (string, error) {
	r, err := s.route(ctx, req)
	return r.eff.Engine, err
}

func (s *Service) route(ctx context.Context, req workitem.StageRequest) (routed, error) {
	workerName := req.StageSpec.Worker
	if workerName == "" {
		workerName = "foreman"
	}
	snap := req.Snapshot
	if snap.ID == "" || len(snap.Files) == 0 {
		if s.Definitions == nil {
			return routed{}, &RuntimeError{Code: ErrSnapshotMissing, Message: "definition snapshot unavailable"}
		}
		var err error
		snap, err = s.Definitions.Snapshot(ctx, req.WorkItem.DefinitionSnapshotID)
		if err != nil {
			return routed{}, &RuntimeError{Code: ErrSnapshotMissing, Message: err.Error()}
		}
	}
	ws, err := s.loadOrBuildSnapshot(ctx, req.WorkItem, snap, workerName)
	if err != nil {
		return routed{}, err
	}
	eff := ws.Effective
	eff.TaskClass = req.TaskClass
	if eff.TaskClass == "" {
		eff.TaskClass = req.StageSpec.TaskClass
	}

	tiers, err := EffectiveModelTiers(s.ModelTiers)
	if err != nil {
		return routed{}, err
	}
	sovereign := strings.EqualFold(strings.TrimSpace(s.WorkspaceMode), "sovereign")

	// A caller's explicit model replaces the worker's own model and router.
	if req.ModelHint != "" {
		eff.Model, eff.Router = req.ModelHint, ""
	}

	// Router resolution (§7): model expression router:<slug>.
	var rd *RouterDecision
	if strings.HasPrefix(eff.Model, "router:") || eff.Router != "" {
		slug := strings.TrimPrefix(eff.Router, "router:")
		if slug == "" {
			slug = strings.TrimPrefix(eff.Model, "router:")
		}
		if strings.TrimSpace(eff.Complexity) == "" && s.PromptClassifier != nil {
			promptText := strings.TrimSpace(req.WorkItem.Title + "\n" + req.WorkItem.Body)
			if promptText != "" {
				clfRes := ClassifyPromptComplexity(ctx, promptText, sovereign, s.PromptClassifier)
				eff.Complexity = clfRes.Label
			}
		}
		rd, err = ResolveRouter(snap, RouterInput{
			RouterSlug: slug, Stage: req.StageName, TaskClass: eff.TaskClass,
			Complexity: eff.Complexity, WorkerRole: eff.WorkerRole,
			RequestedModel: req.ModelHint, BaseEngine: eff.Engine, BaseModel: "",
			Sovereign: sovereign, Tiers: tiers,
		})
		if err != nil {
			return routed{}, err
		}
		if v, _ := rd.Resolved["engine"].(string); v != "" && ValidEngine(v) {
			eff.Engine = v
		}
		if v, _ := rd.Resolved["model"].(string); v != "" {
			eff.Model = v
		}
		if v, _ := rd.Resolved["reasoningLevel"].(string); v != "" {
			eff.ReasoningLevel = v
		}
		if v, _ := rd.Resolved["tier_slug"].(string); v != "" {
			eff.ModelTier = v
			eff.ModelTierKind, _ = rd.Resolved["tier_kind"].(string)
		}
	} else if IsTierModel(eff.Model) {
		// W16 semantic tier on worker/core model: AEGIS_MODEL_TIERS is the
		// centralized authority and overrides the definition's model string.
		// Tier engine overrides the worker default engine; a later W15
		// sovereign registry check still applies to the concrete model.
		tres, terr := resolveTierExpression(eff.Model, "", eff.Engine, tiers, sovereign)
		if terr != nil {
			return routed{}, terr
		}
		requestedModel := eff.Model
		eff.Engine, eff.Model = tres.Engine, tres.Model
		eff.ModelTier, eff.ModelTierKind = tres.Slug, tres.TierKind
		rd = &RouterDecision{
			Router: "model_tier", Via: "default",
			Requested: map[string]any{"engine": tres.Engine, "model": requestedModel, "model_expr": requestedModel},
			Resolved:  tierDecisionFields(tres),
		}
	}
	if !ValidEngine(eff.Engine) {
		return routed{}, &RuntimeError{Code: "E0520_ENGINE_OR_PROFILE_UNKNOWN", Message: "engine " + eff.Engine}
	}
	return routed{workerName: workerName, snap: snap, ws: ws, eff: eff, decision: rd}, nil
}

// Prepare implements workitem.WorkerResolver (F16 seam, F17 §5/§7/§10).
func (s *Service) Prepare(ctx context.Context, req workitem.StageRequest) (workitem.PreparedInvocation, error) {
	if strings.TrimSpace(req.StageSpec.Prompt) == "" {
		return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrStagePromptMissing, Message: "empty stage prompt"}
	}
	r, err := s.route(ctx, req)
	if err != nil {
		return workitem.PreparedInvocation{}, err
	}
	workerName, snap, ws, eff, rd := r.workerName, r.snap, r.ws, r.eff, r.decision
	// W15: server-side local registry overrides any tier declared by the
	// definition; a sovereign workspace never routes outside it.
	if strings.EqualFold(strings.TrimSpace(s.WorkspaceMode), "sovereign") &&
		len(s.SovereignLocalModels) > 0 && eff.Model != "" && !s.SovereignLocalModels[eff.Model] {
		return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrSovereignCloudRouteDenied,
			Message: "resolved model " + eff.Model + " is not in the sovereign local registry"}
	}
	// F17-F5/C5: re-check auth.secretName against the FINAL engine after router.
	if err := validateFinalAuth(snap, workerName, eff.Engine, ws.Effective.Secrets); err != nil {
		return workitem.PreparedInvocation{}, err
	}
	if eff.Profile == "readonly" && !readonlyCapable(eff.Engine) {
		return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrProfileUnsupported, Message: "readonly unsupported for engine " + eff.Engine}
	}

	if eff.WorkerRole == "implement" && chatOnly(eff.Engine) {
		return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrEngineNoTools,
			Message: "engine " + eff.Engine + " cannot change code; use an engine with tools for an implement worker"}
	}

	// Budget sub-ceiling (W9): never raise work item limit.
	capTenths := req.WorkItem.BudgetLimitTenths
	if eff.BudgetMaxUsd > 0 {
		workerCap := int64(math.Round(eff.BudgetMaxUsd * 1000))
		if workerCap < capTenths {
			capTenths = workerCap
		}
	}
	if s.Budget != nil && capTenths > 0 && int64(s.Budget.Spent(req.WorkItem.BudgetTaskID)) >= capTenths {
		return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrBudgetExhausted, Message: "budget sub-ceiling reached"}
	}

	grounding := req.Grounding
	if g, ok := req.Context["grounding"].(string); ok && g != "" {
		grounding = g
	}
	visible, activated, err := DiscoverSkills(snap, workerName, req.StageSpec.Prompt+" "+req.StageSpec.Prompt, req.WorkItem.Title, req.WorkItem.Body)
	if err != nil {
		return workitem.PreparedInvocation{}, err
	}
	stagePrompt := req.StageSpec.Prompt
	if (strings.TrimSpace(req.WorkItem.Title) != "" || strings.TrimSpace(req.WorkItem.Body) != "") &&
		req.Kind != workitem.KindForemanTurn {
		var sb strings.Builder
		sb.WriteString(stagePrompt)
		sb.WriteString("\n\n## Work Item\n")
		if req.WorkItem.ID != "" {
			sb.WriteString("ID: ")
			sb.WriteString(req.WorkItem.ID)
			sb.WriteString("\n")
		}
		if strings.TrimSpace(req.WorkItem.Title) != "" {
			sb.WriteString("Title: ")
			sb.WriteString(strings.TrimSpace(req.WorkItem.Title))
			sb.WriteString("\n")
		}
		if strings.TrimSpace(req.WorkItem.Body) != "" {
			sb.WriteString(strings.TrimSpace(req.WorkItem.Body))
			sb.WriteString("\n")
		}
		sb.WriteString("\nFocus strictly on the Work Item above. When finished, end with a fenced ```aegis-output JSON block: {\"summary\":\"...\",\"outputs\":{},\"pr_url\":\"\",\"branch\":\"\"}")
		stagePrompt = sb.String()
	}
	if chatOnly(eff.Engine) {
		stagePrompt += "\n\n" + noToolsNotice
	}
	var execBudget *ExecutionBudget
	timeoutMin := intFromAny(req.Context["stage_timeout_minutes"])
	maxEntries := intFromAny(req.Context["max_entries"])
	hasVerify := len(req.StageSpec.VerifyCommands) > 0 || req.StageSpec.MaxAddedLines > 0 || len(req.StageSpec.ForbiddenPaths) > 0
	if timeoutMin > 0 || hasVerify {
		execBudget = &ExecutionBudget{
			StageTimeoutMinutes: timeoutMin,
			MaxAddedLines:       req.StageSpec.MaxAddedLines,
			ForbiddenPaths:      req.StageSpec.ForbiddenPaths,
			Attempt:             req.Attempt,
			MaxEntries:          maxEntries,
			HasHarnessVerify:    hasVerify,
		}
	}
	rules := []string{blueprint.UntrustedInputRule}
	if mayAsk, _ := req.Context["may_ask"].(bool); mayAsk {
		rules = append(rules, blueprint.NeedsInputRule)
	}
	playbooks, _ := req.Context["playbooks"].(string)
	prompt, tokens, err := ComposePrompt(ComposeInput{
		Instructions: ws.Instructions, StagePrompt: stagePrompt, Playbooks: playbooks, Rules: rules, Budget: execBudget,
		Catalog: visible, Skills: activated, Grounding: grounding, MaxTokens: s.maxPromptTokens(),
	})
	if err != nil {
		return workitem.PreparedInvocation{}, err
	}
	sum := sha256.Sum256([]byte(prompt))
	scopePath, _ := req.Context["scope_path"].(string)
	sessionMaterial := req.WorkItem.ID + "|" + scopePath + "|" + workerName
	ctxMode := req.StageSpec.ContextMode
	if ctxMode == "" {
		ctxMode, _ = req.Context["context_mode"].(string)
	}
	if ctxMode == "blind_review" {
		// F16-Δ12: blind review always uses a fresh, per-attempt SessionID down
		// to node-daemon so reviewer engines cannot resume an earlier session.
		uniq := req.StageRunID
		if uniq == "" {
			uniq = req.RunID
		}
		sessionMaterial += "|blind_review|" + uniq
	}
	sessionSum := sha256.Sum256([]byte(sessionMaterial))
	sessionID := "sess_" + hex.EncodeToString(sessionSum[:])[:24]

	workloadToken, jti := "", ""
	if eff.EgressBroker {
		if s.WorkloadTokenIssuer == nil {
			return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrBrokerPolicyDenied, Message: "egressBroker enabled without workload token issuer"}
		}
		workloadToken, jti, err = s.WorkloadTokenIssuer(req.RunID, req.WorkItem.WorkspaceID, req.WorkItem.CreatedBy, workerName)
		if err != nil {
			return workitem.PreparedInvocation{}, &RuntimeError{Code: ErrBrokerPolicyDenied, Message: err.Error()}
		}
	}

	invID, err := newWorkerID("winv_")
	if err != nil {
		return workitem.PreparedInvocation{}, err
	}
	skillNames := make([]string, 0, len(activated))
	for _, sk := range activated {
		skillNames = append(skillNames, sk.Name)
	}
	inv := WorkerInvocation{
		ID: invID, WorkItemID: req.WorkItem.ID, StageRunID: req.StageRunID,
		WorkerSnapshotID: ws.ID, WorkerName: workerName, Stage: req.StageName,
		Attempt: req.Attempt, RunID: req.RunID, TaskID: req.WorkItem.BudgetTaskID,
		State: "queued", Engine: eff.Engine, Model: eff.Model,
		ReasoningLevel: eff.ReasoningLevel, Profile: eff.Profile,
		Isolation:   orDefault(eff.Isolation, IsolationContainer),
		WorkloadJTI: jti, RouterDecision: rd,
		PromptSHA256: hex.EncodeToString(sum[:]), PromptTokensEst: tokens,
		SkillNames: skillNames, BudgetCapTenths: capTenths, CreatedAt: s.now(),
	}
	if s.Store != nil {
		if _, err := s.Store.CreateInvocation(ctx, inv); err != nil {
			return workitem.PreparedInvocation{}, err
		}
	}
	// W13: gateway forces the isolation tier as a required runner label so a
	// node advertising only plain Docker cannot receive gvisor/microvm runs.
	labels := append([]string{}, eff.RunnerLabels...)
	isoLabel := "isolation:" + inv.Isolation
	if !stringInSlice(labels, isoLabel) {
		labels = append(labels, isoLabel)
	}
	out := workitem.PreparedInvocation{
		Prompt: prompt, PromptSHA256: hex.EncodeToString(sum[:]),
		Engine: eff.Engine, Model: eff.Model, ReasoningLevel: eff.ReasoningLevel,
		Profile: eff.Profile, SessionID: sessionID, RunnerLabels: labels,
		Isolation: inv.Isolation, EgressBroker: eff.EgressBroker,
		WorkloadToken: workloadToken, WorkerInvocationID: inv.ID, BudgetCapTenths: capTenths,
		MCPServers: NormalizeMCPServerDefs(ResolveWorkerMCPDefs(snap, workerName)),
	}
	if rd != nil {
		b, _ := json.Marshal(rd)
		_ = json.Unmarshal(b, &out.RouterDecision)
	}
	return out, nil
}

func (s *Service) loadOrBuildSnapshot(ctx context.Context, wi workitem.WorkItem, snap definition.Snapshot, workerName string) (WorkerSnapshot, error) {
	stored := s.Store != nil && wi.ID != "" // no item yet: only asking
	if stored {
		if ws, err := s.Store.GetSnapshot(ctx, wi.ID, workerName); err == nil {
			// Re-verify definition isolation/egressBroker floor on cached snapshots
			// without pre-empting W15 sovereign cloud-tier checks in Prepare.
			if err := applySecurityFloor(&ws, snap, ""); err != nil {
				return WorkerSnapshot{}, err
			}
			return ws, nil
		}
	}
	id, err := newWorkerID("wsnap_")
	if err != nil {
		return WorkerSnapshot{}, err
	}
	ws, err := BuildSnapshot(id, wi.ID, wi.FactoryID, snap, workerName)
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if err := applySecurityFloor(&ws, snap, s.WorkspaceMode); err != nil {
		return WorkerSnapshot{}, err
	}
	if stored {
		created, err := s.Store.UpsertSnapshot(ctx, ws)
		if err == nil {
			return created, nil
		}
	}
	return ws, nil
}

// LinkStageRun attaches stage_run_id to the invocation created during Prepare
// once stage_runs has been persisted.
func (s *Service) LinkStageRun(ctx context.Context, runID, stageRunID string) error {
	if s.Store == nil || runID == "" || stageRunID == "" {
		return nil
	}
	if linker, ok := s.Store.(interface {
		LinkInvocationStageRun(ctx context.Context, runID, stageRunID string) error
	}); ok {
		return linker.LinkInvocationStageRun(ctx, runID, stageRunID)
	}
	return nil
}

// MarkInvocation updates the terminal/live state of one invocation by run_id.
func (s *Service) MarkInvocation(ctx context.Context, runID, state, errCode, errMsg string) error {
	if s.Store == nil || runID == "" {
		return nil
	}
	return s.Store.MarkInvocation(ctx, runID, state, errCode, errMsg)
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func isolationRank(v string) int {
	switch v {
	case IsolationGVisor:
		return 1
	case IsolationMicroVM:
		return 2
	default:
		return 0
	}
}

// applySecurityFloor enforces W13/W14 against silent downgrade. A worker may
// raise isolation above its factory/defaults declaration but never lower it;
// a sovereign workspace has a gvisor floor. Likewise a worker cannot disable
// egressBroker when an upper layer enabled it. Fail closed on violation.
func applySecurityFloor(ws *WorkerSnapshot, snap definition.Snapshot, workspaceMode string) error {
	tree, diags := definition.Parse(snap.Files)
	if tree == nil {
		return &RuntimeError{Code: ErrSnapshotMissing, Message: "definition snapshot could not be parsed: " + fmt.Sprint(diags)}
	}
	floor := ""
	if tree.Factory.XAegis != nil {
		if v, ok := tree.Factory.XAegis["isolation"].(string); ok {
			floor = strings.TrimSpace(v)
		}
	}
	if tree.Factory.WorkerDefaults != nil && tree.Factory.WorkerDefaults.XAegis != nil {
		if v, ok := tree.Factory.WorkerDefaults.XAegis["isolation"].(string); ok {
			if isolationRank(strings.TrimSpace(v)) > isolationRank(floor) {
				floor = strings.TrimSpace(v)
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(workspaceMode), "sovereign") && isolationRank(floor) < isolationRank(IsolationGVisor) {
		floor = IsolationGVisor
	}
	if isolationRank(ws.Effective.Isolation) < isolationRank(floor) {
		return &RuntimeError{Code: errExtensionShape,
			Message: fmt.Sprintf("worker %q isolation %q below security floor %q", ws.WorkerName, ws.Effective.Isolation, floor)}
	}
	brokerFloor := false
	if tree.Factory.XAegis != nil {
		if v, ok := tree.Factory.XAegis["egressBroker"]; ok {
			brokerFloor = brokerDeclEnabled(v)
		}
	}
	if tree.Factory.WorkerDefaults != nil && tree.Factory.WorkerDefaults.XAegis != nil {
		if v, ok := tree.Factory.WorkerDefaults.XAegis["egressBroker"]; ok {
			brokerFloor = brokerFloor || brokerDeclEnabled(v)
		}
	}
	if brokerFloor && !ws.Effective.EgressBroker {
		return &RuntimeError{Code: ErrBrokerPolicyDenied,
			Message: fmt.Sprintf("worker %q cannot disable egressBroker enabled by an upper layer", ws.WorkerName)}
	}
	return nil
}

// validateFinalAuth re-runs E0529 against the engine chosen by the router (C5).
func validateFinalAuth(snap definition.Snapshot, workerName, engine string, secrets []string) error {
	tree, diags := definition.Parse(snap.Files)
	if tree == nil {
		return &RuntimeError{Code: ErrSnapshotMissing, Message: "definition snapshot could not be parsed: " + fmt.Sprint(diags)}
	}
	w, ok := tree.Workers[workerName]
	if !ok {
		return &RuntimeError{Code: ErrWorkerUnknown, Message: "worker " + workerName + " not in definition snapshot"}
	}
	var wd *definition.WorkerDefaults
	if tree.Factory.WorkerDefaults != nil {
		wd = tree.Factory.WorkerDefaults
	} else {
		wd = tree.Factory.AgentDefaults
	}
	return validateHarnessAuth(mergeHarness(harnessOf(wd), w.Harness), secrets, engine, workerName)
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func brokerDeclEnabled(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case map[string]any:
		b, _ := t["enabled"].(bool)
		return b
	default:
		return false
	}
}
