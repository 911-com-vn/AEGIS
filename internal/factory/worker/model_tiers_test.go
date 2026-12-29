package worker

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

const tierEnvFixture = `{
  "local-fast": {"engine": "deepseek", "model": "local-slm-14b", "tierKind": "local"},
  "mini":       {"model": "claude-haiku-4-5", "tierKind": "cloud"},
  "pro":        {"model": "claude-sonnet-4-6", "tierKind": "cloud"}
}`

func TestLoadModelTiersFromEnvValidation(t *testing.T) {
	reg, err := LoadModelTiersFromEnv("")
	if err != nil || reg != nil {
		t.Fatalf("empty env: reg=%v err=%v", reg, err)
	}
	reg, err = LoadModelTiersFromEnv(tierEnvFixture)
	if err != nil || len(reg.Tiers) != 3 {
		t.Fatalf("valid env: reg=%v err=%v", reg, err)
	}
	for _, raw := range []string{
		`{bad json`,
		`{"mini": {"model": "claude-haiku-4-5", "tierKind": "unknown"}}`,
		`{"mini": {"model": "router:nested", "tierKind": "cloud"}}`,
		`{"BAD SLUG": {"model": "m", "tierKind": "local"}}`,
		`{"mini": {"model": "m", "tierKind": "cloud", "engine": "unknown-engine"}}`,
	} {
		if _, err := LoadModelTiersFromEnv(raw); err == nil {
			t.Errorf("expected E0524 for %s, got nil", raw)
		} else if code := reqErrorCode(err); code != ErrRouterTargetInvalid {
			t.Errorf("code=%q want %s for %s", code, ErrRouterTargetInvalid, raw)
		}
	}
}

// tierRouterSnap has rule 0 with explicit engine, rule 1 without engine, and a
// default that varies by complexity, so tier-vs-rule-vs-router precedence is
// observable.
func tierRouterSnap() definition.Snapshot {
	return testSnap(map[string]string{
		"factory.yaml": "schemaVersion: \"0.2.0\"\nname: tiers\nrepositories: []\nx-aegis: {}\n",
		"routers/tiers.yaml": `x-aegis:
  type: complexity
  engine: codex
  default: tier:pro
  routing:
    easy: tier:mini
    hard: tier:local-fast
  rules:
    - when: { stage: review }
      engine: codex
      model: tier:mini
      reasoningLevel: high
      tier: cloud
    - when: { stage: implement }
      model: tier:local-fast
`,
	})
}

func TestResolveRouterSemanticTierPrecedence(t *testing.T) {
	reg, err := LoadModelTiersFromEnv(tierEnvFixture)
	if err != nil {
		t.Fatal(err)
	}
	snap := tierRouterSnap()

	// Rule with explicit engine=codex beats tier.engine=deepseek; concrete model
	// comes from AEGIS_MODEL_TIERS ("mini" -> claude-haiku-4-5).
	d, err := ResolveRouter(snap, RouterInput{
		RouterSlug: "tiers", Stage: "review", BaseEngine: "claude", Tiers: reg,
	})
	if err != nil {
		t.Fatalf("review rule: %v", err)
	}
	if got := d.Resolved["engine"]; got != EngineCodex {
		t.Errorf("rule engine precedence engine=%v want codex", got)
	}
	if got := d.Resolved["model"]; got != "claude-haiku-4-5" {
		t.Errorf("env tier precedence model=%v want claude-haiku-4-5", got)
	}
	if got := d.Resolved["tier_slug"]; got != "mini" || d.Resolved["tier_kind"] != TierCloud {
		t.Errorf("effective tier missing: %#v", d.Resolved)
	}

	// Rule without explicit engine: tier.engine (deepseek) beats router.engine (codex).
	d, err = ResolveRouter(snap, RouterInput{
		RouterSlug: "tiers", Stage: "implement", BaseEngine: "claude", Tiers: reg,
	})
	if err != nil {
		t.Fatalf("implement rule: %v", err)
	}
	if got := d.Resolved["engine"]; got != EngineDeepSeek || d.Resolved["model"] != "local-slm-14b" {
		t.Errorf("tier engine precedence: %#v", d.Resolved)
	}
	if got := d.Resolved["tier_kind"]; got != TierLocal {
		t.Errorf("tier_kind=%v want local", got)
	}

	// Complexity default -> tier:pro resolved via env.
	d, err = ResolveRouter(snap, RouterInput{
		RouterSlug: "tiers", Complexity: "medium", BaseEngine: "claude", Tiers: reg,
	})
	if err != nil {
		t.Fatalf("default: %v", err)
	}
	if got := d.Resolved["model"]; got != "claude-sonnet-4-6" {
		t.Errorf("default tier model=%v", got)
	}

	// Sovereign denies tierKind=cloud, even though the rule declares tier=cloud.
	_, err = ResolveRouter(snap, RouterInput{
		RouterSlug: "tiers", Stage: "review", BaseEngine: "claude", Sovereign: true, Tiers: reg,
	})
	if code := reqErrorCode(err); code != ErrSovereignCloudRouteDenied {
		t.Fatalf("sovereign cloud tier code=%q want %s", code, ErrSovereignCloudRouteDenied)
	}

	// Unknown tier fails closed.
	_, err = ResolveRouter(snap, RouterInput{
		RouterSlug: "tiers", Complexity: "medium", Tiers: &ModelTierRegistry{Tiers: map[string]ModelTier{}},
	})
	if code := reqErrorCode(err); code != ErrRouterTargetInvalid {
		t.Fatalf("unknown tier code=%q want %s", code, ErrRouterTargetInvalid)
	}
}

type tierMemoryStore struct {
	snapshots   map[string]WorkerSnapshot
	invocations []WorkerInvocation
}

func newTierMemoryStore() *tierMemoryStore {
	return &tierMemoryStore{snapshots: map[string]WorkerSnapshot{}}
}

func (s *tierMemoryStore) UpsertSnapshot(_ context.Context, sn WorkerSnapshot) (WorkerSnapshot, error) {
	s.snapshots[sn.WorkItemID+"|"+sn.WorkerName] = sn
	return sn, nil
}
func (s *tierMemoryStore) GetSnapshot(_ context.Context, wi, name string) (WorkerSnapshot, error) {
	if sn, ok := s.snapshots[wi+"|"+name]; ok {
		return sn, nil
	}
	return WorkerSnapshot{}, ErrNotFound
}
func (s *tierMemoryStore) ListSnapshots(_ context.Context, _ string) ([]WorkerSnapshot, error) {
	return nil, nil
}
func (s *tierMemoryStore) CreateInvocation(_ context.Context, inv WorkerInvocation) (WorkerInvocation, error) {
	s.invocations = append(s.invocations, inv)
	return inv, nil
}
func (s *tierMemoryStore) GetInvocation(_ context.Context, _ string) (WorkerInvocation, error) {
	return WorkerInvocation{}, ErrNotFound
}
func (s *tierMemoryStore) MarkInvocation(_ context.Context, _, _, _, _ string) error { return nil }

func tierPrepareInput(snap definition.Snapshot, workerName string) workitem.StageRequest {
	return workitem.StageRequest{
		RunID:      "run_tier_1",
		StageRunID: "srun_tier_1",
		Attempt:    1,
		WorkItem: workitem.WorkItem{
			ID: "wi_tier_1", FactoryID: snap.FactoryID,
			DefinitionSnapshotID: snap.ID, CreatedBy: "usr_tester",
		},
		StageName: "implement",
		StageSpec: blueprint.StageSpec{
			Worker: workerName, Prompt: "Implement the tier resolution.",
		},
		Snapshot: snap,
	}
}

func TestPrepareResolvesWorkerCoreModelTier(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml":            "schemaVersion: \"0.2.0\"\nname: tiers\nrepositories: []\nx-aegis: {}\n",
		"workers/coder/worker.md": "---\nworkerRole: implement\nx-aegis:\n  model: tier:pro\n---\nYou are a coder.",
	})
	store := newTierMemoryStore()
	reg, _ := LoadModelTiersFromEnv(tierEnvFixture)
	svc := &Service{Store: store, Definitions: tierDefReader{snap}, ModelTiers: reg, WorkspaceMode: "hybrid"}

	prep, err := svc.Prepare(context.Background(), tierPrepareInput(snap, "coder"))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prep.Model != "claude-sonnet-4-6" || prep.Engine != EngineClaude {
		t.Fatalf("resolved = %s/%s, want claude/claude-sonnet-4-6", prep.Engine, prep.Model)
	}
	resolved, _ := prep.RouterDecision["resolved"].(map[string]any)
	if resolved["tier_slug"] != "pro" || resolved["tier_kind"] != TierCloud {
		t.Fatalf("effective tier missing from router_decision: %#v", prep.RouterDecision)
	}
	if len(store.invocations) != 1 || store.invocations[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("invocation model missing: %#v", store.invocations)
	}
	if store.invocations[0].RouterDecision == nil || store.invocations[0].RouterDecision.Resolved["tier_slug"] != "pro" {
		t.Fatalf("invocation router_decision missing: %#v", store.invocations[0].RouterDecision)
	}

	// Asking for the engine alone gives the same answer and leaves no trace.
	store3 := newTierMemoryStore()
	asking := *svc
	asking.Store = store3
	ask := tierPrepareInput(snap, "coder")
	ask.WorkItem.ID, ask.StageSpec.Prompt = "", ""
	if engine, err := asking.EngineFor(context.Background(), ask); err != nil || engine != prep.Engine {
		t.Fatalf("EngineFor = %q, %v", engine, err)
	}
	if len(store3.invocations) != 0 || len(store3.snapshots) != 0 {
		t.Fatalf("EngineFor stored %v %v", store3.invocations, store3.snapshots)
	}

	// Env authority: retarget the same slug, definition unchanged.
	t.Setenv(ModelTierEnv, `{"pro":{"model":"claude-opus-4-6","tierKind":"cloud"}}`)
	svc.ModelTiers = nil // load from env
	store2 := newTierMemoryStore()
	svc.Store = store2
	prep2, err := svc.Prepare(context.Background(), tierPrepareInput(snap, "coder"))
	if err != nil {
		t.Fatalf("Prepare with env retarget: %v", err)
	}
	if prep2.Model != "claude-opus-4-6" {
		t.Fatalf("env authority model=%q want claude-opus-4-6", prep2.Model)
	}

	// Sovereign denies cloud tier; unknown tier -> E0524.
	svc.WorkspaceMode = "sovereign"
	if _, err := svc.Prepare(context.Background(), tierPrepareInput(snap, "coder")); reqErrorCode(err) != ErrSovereignCloudRouteDenied {
		t.Fatalf("sovereign code=%q (%v)", reqErrorCode(err), err)
	}
	svc.WorkspaceMode = "hybrid"
	svc.ModelTiers = &ModelTierRegistry{Tiers: map[string]ModelTier{}}
	if _, err := svc.Prepare(context.Background(), tierPrepareInput(snap, "coder")); reqErrorCode(err) != ErrRouterTargetInvalid {
		t.Fatalf("unknown tier code=%q (%v)", reqErrorCode(err), err)
	}
}

type tierDefReader struct{ snap definition.Snapshot }

func (r tierDefReader) Snapshot(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}
func (r tierDefReader) ActiveDefinition(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}
