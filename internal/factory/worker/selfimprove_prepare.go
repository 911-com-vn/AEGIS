package worker

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/selfimprove"
)

var _ selfimprove.ImprovementPreparer = (*Service)(nil)

// isolationFloorFor computes the W13 security floor declared by the factory,
// workerDefaults or the sovereign workspace mode.
func isolationFloorFor(tree *definition.Tree, workspaceMode string) string {
	floor := ""
	if tree != nil && tree.Factory.XAegis != nil {
		if v, ok := tree.Factory.XAegis["isolation"].(string); ok {
			floor = strings.TrimSpace(v)
		}
	}
	if tree != nil && tree.Factory.WorkerDefaults != nil && tree.Factory.WorkerDefaults.XAegis != nil {
		if v, ok := tree.Factory.WorkerDefaults.XAegis["isolation"].(string); ok {
			s := strings.TrimSpace(v)
			if isolationRank(s) > isolationRank(floor) {
				floor = s
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(workspaceMode), "sovereign") && isolationRank(floor) < isolationRank(IsolationGVisor) {
		floor = IsolationGVisor
	}
	return floor
}

// PrepareImprovement resolves the F17 security floor for a self-improvement
// run (F20-F1). Improvement runs are not work items, but they execute untrusted
// model output with provider/repo credentials, so they must receive the same
// LoadConfigLayers + isolation floor + sovereign/readonly checks as a worker
// invocation. The egressBroker is ALWAYS on and a workload token is mandatory:
// there is no fallback path that hands the container a real API key.
func (s *Service) PrepareImprovement(ctx context.Context, in selfimprove.PrepareInput) (selfimprove.PrepareOutput, error) {
	_ = ctx
	workerName := strings.TrimSpace(in.WorkerName)
	if workerName == "" {
		workerName = "self_improve"
	}
	snap := in.Snapshot
	if snap.ID == "" || len(snap.Files) == 0 {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrSnapshotMissing, Message: "definition snapshot unavailable for improvement run"}
	}
	tree, err := parseSnapshotTree(snap)
	if err != nil {
		return selfimprove.PrepareOutput{}, err
	}
	_, _, workers, err := loadConfigLayers(snap)
	if err != nil {
		return selfimprove.PrepareOutput{}, err
	}
	var eff EffectiveConfig
	declared := false
	if rw, ok := workers[workerName]; ok {
		eff = rw.Effective
		declared = true
	} else {
		// Virtual worker: inherit the factory -> workerDefaults layers exactly
		// like a declared worker, so a factory-declared isolation/broker floor
		// still applies.
		wd := tree.Factory.WorkerDefaults
		if wd == nil {
			wd = tree.Factory.AgentDefaults
		}
		factoryDecl, derr := parseConfigDecl(tree.Factory.XAegis)
		if derr != nil {
			return selfimprove.PrepareOutput{}, derr
		}
		var defaultsDecl configDecl
		if wd != nil {
			defaultsDecl, derr = parseConfigDecl(wd.XAegis)
			if derr != nil {
				return selfimprove.PrepareOutput{}, derr
			}
		}
		merged := mergeConfigDecl(factoryDecl, defaultsDecl)
		vw := definition.Worker{Name: workerName, WorkerRole: "custom", Path: "workers/" + workerName + "/worker.md"}
		rw, rerr := resolveWorkerConfig(tree, wd, vw, merged)
		if rerr != nil {
			return selfimprove.PrepareOutput{}, rerr
		}
		eff = rw.Effective
	}
	if eff.WorkerName == "" {
		eff.WorkerName = workerName
	}

	// Guidance from self-improvement/agent.md may pick engine/model/profile and
	// add runner labels, but cannot disable readonly or lower the floor.
	if g := strings.TrimSpace(in.Engine); g != "" {
		if !ValidEngine(g) {
			return selfimprove.PrepareOutput{}, &RuntimeError{Code: "E0520_ENGINE_OR_PROFILE_UNKNOWN", Message: "engine " + g}
		}
		eff.Engine = g
	}
	if m := strings.TrimSpace(in.Model); m != "" {
		eff.Model = m
	}
	if r := strings.TrimSpace(in.ReasoningLevel); r != "" {
		eff.ReasoningLevel = r
	}
	if p := strings.TrimSpace(in.Profile); p != "" {
		if p != "readonly" {
			return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrProfileUnsupported, Message: "profile " + p}
		}
		eff.Profile = "readonly"
	}
	if len(in.RunnerLabels) > 0 {
		eff.RunnerLabels = append([]string{}, in.RunnerLabels...)
	}
	// F20-F1: improvement runs always cross the egress broker boundary.
	eff.EgressBroker = true

	if floor := isolationFloorFor(tree, s.WorkspaceMode); isolationRank(floor) > isolationRank(eff.Isolation) {
		eff.Isolation = floor
	}
	if eff.Isolation == "" {
		eff.Isolation = IsolationContainer
	}
	switch eff.Isolation {
	case IsolationContainer, IsolationGVisor, IsolationMicroVM:
	default:
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: errExtensionShape, Message: "invalid isolation tier " + eff.Isolation}
	}

	tiers, err := EffectiveModelTiers(s.ModelTiers)
	if err != nil {
		return selfimprove.PrepareOutput{}, err
	}
	sovereign := strings.EqualFold(strings.TrimSpace(s.WorkspaceMode), "sovereign")
	if strings.HasPrefix(eff.Model, "router:") || eff.Router != "" {
		slug := strings.TrimPrefix(eff.Router, "router:")
		if slug == "" {
			slug = strings.TrimPrefix(eff.Model, "router:")
		}
		rd, rerr := ResolveRouter(snap, RouterInput{
			RouterSlug: slug, Stage: "self_improvement", TaskClass: eff.TaskClass,
			Complexity: eff.Complexity, WorkerRole: eff.WorkerRole,
			BaseEngine: eff.Engine, BaseModel: "", Sovereign: sovereign, Tiers: tiers,
		})
		if rerr != nil {
			return selfimprove.PrepareOutput{}, rerr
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
	} else if IsTierModel(eff.Model) {
		tres, terr := resolveTierExpression(eff.Model, "", eff.Engine, tiers, sovereign)
		if terr != nil {
			return selfimprove.PrepareOutput{}, terr
		}
		eff.Engine, eff.Model = tres.Engine, tres.Model
	}
	if !ValidEngine(eff.Engine) {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: "E0520_ENGINE_OR_PROFILE_UNKNOWN", Message: "engine " + eff.Engine}
	}
	if sovereign && len(s.SovereignLocalModels) > 0 && eff.Model != "" && !s.SovereignLocalModels[eff.Model] {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrSovereignCloudRouteDenied,
			Message: "resolved model " + eff.Model + " is not in the sovereign local registry"}
	}
	if declared {
		if err := validateFinalAuth(snap, workerName, eff.Engine, eff.Secrets); err != nil {
			return selfimprove.PrepareOutput{}, err
		}
	}
	if eff.Profile == "readonly" && !readonlyCapable(eff.Engine) {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrProfileUnsupported, Message: "readonly unsupported for engine " + eff.Engine}
	}
	if s.WorkloadTokenIssuer == nil {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrBrokerPolicyDenied,
			Message: "egressBroker is required for improvement runs but no workload token issuer is configured"}
	}
	token, _, terr := s.WorkloadTokenIssuer(in.RunID, in.WorkspaceID, in.PrincipalID, workerName)
	if terr != nil || strings.TrimSpace(token) == "" {
		return selfimprove.PrepareOutput{}, &RuntimeError{Code: ErrBrokerPolicyDenied, Message: "workload token issuance failed"}
	}
	invID, err := newWorkerID("winv_")
	if err != nil {
		return selfimprove.PrepareOutput{}, err
	}
	labels := append([]string{}, eff.RunnerLabels...)
	isoLabel := "isolation:" + eff.Isolation
	if !stringInSlice(labels, isoLabel) {
		labels = append(labels, isoLabel)
	}
	return selfimprove.PrepareOutput{
		Engine:             eff.Engine,
		Model:              eff.Model,
		ReasoningLevel:     eff.ReasoningLevel,
		Profile:            eff.Profile,
		Isolation:          eff.Isolation,
		EgressBroker:       true,
		WorkloadToken:      token,
		WorkerInvocationID: invID,
		RunnerLabels:       labels,
	}, nil
}
