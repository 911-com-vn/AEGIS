package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

// testSnap builds a definition snapshot from path -> content.
func testSnap(files map[string]string) definition.Snapshot {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]definition.File, 0, len(paths))
	for _, p := range paths {
		out = append(out, definition.File{Path: p, Content: files[p]})
	}
	return definition.Snapshot{ID: "fdef_test", FactoryID: "fac_test", Files: out}
}

func testWorkerMD(frontmatter, body string) string {
	return "---\n" + frontmatter + "\n---\n" + body
}

func reqErrorCode(err error) string {
	var re *RuntimeError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

func expectCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	if got := reqErrorCode(err); got != want {
		t.Fatalf("expected error code %s, got %q (%v)", want, got, err)
	}
}

func TestConfigInheritanceKeyByKey(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  runner: linux-standard
  x-aegis:
    engine: codex
    model: default-model
    isolation: gvisor
    egressBroker: { enabled: true }
    reasoningLevel: low
    budget: { maxUsdPerTask: 2.5 }
x-aegis:
  engine: claude
  model: factory-model
  taskClass: factory-class
  complexity: medium
  reasoningLevel: medium
  isolation: microvm
  egressBroker: { enabled: false }
  budget: { maxUsdPerTask: 5 }
`,
		"workers/worker-a/worker.md": testWorkerMD("workerRole: implement\nx-aegis:\n  model: worker-model\n  complexity: hard", "A"),
		"workers/worker-b/worker.md": testWorkerMD("workerRole: implement\nx-aegis:\n  engine: deepseek\n  budget: { maxRunsPerTask: 3 }", "B"),
		"workers/worker-c/worker.md": testWorkerMD("workerRole: implement", "C"),
	})

	factoryLayer, defaults, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	if factoryLayer.Engine != "claude" || factoryLayer.Model != "factory-model" || factoryLayer.TaskClass != "factory-class" ||
		factoryLayer.Isolation != "microvm" || factoryLayer.BudgetMaxUsd != 5 || !factoryLayer.HasBudgetMaxUsd {
		t.Fatalf("unexpected factory layer: %+v", factoryLayer)
	}
	if factoryLayer.EgressBroker == nil || *factoryLayer.EgressBroker {
		t.Fatalf("factory egressBroker should be declared false, got %v", factoryLayer.EgressBroker)
	}
	if defaults.Engine != "codex" || defaults.Model != "default-model" || defaults.Isolation != "gvisor" ||
		defaults.ReasoningLevel != "low" || defaults.BudgetMaxUsd != 2.5 || !defaults.HasBudgetMaxUsd || defaults.TaskClass != "" {
		t.Fatalf("unexpected defaults layer: %+v", defaults)
	}
	if defaults.EgressBroker == nil || !*defaults.EgressBroker {
		t.Fatalf("defaults egressBroker should be declared true, got %v", defaults.EgressBroker)
	}

	a := workers["worker-a"].Effective
	if a.Engine != "codex" { // inherited from workerDefaults
		t.Errorf("worker-a engine = %q, want codex", a.Engine)
	}
	if a.Model != "worker-model" || a.Complexity != "hard" || a.TaskClass != "factory-class" {
		t.Errorf("worker-a model/complexity/taskClass = %q/%q/%q", a.Model, a.Complexity, a.TaskClass)
	}
	if a.ReasoningLevel != "low" || a.Isolation != "gvisor" || !a.EgressBroker {
		t.Errorf("worker-a reasoning/isolation/egress = %q/%q/%v", a.ReasoningLevel, a.Isolation, a.EgressBroker)
	}
	if a.BudgetMaxUsd != 2.5 { // workerDefaults budget replaces factory budget
		t.Errorf("worker-a budget = %v, want 2.5", a.BudgetMaxUsd)
	}
	if a.Runner != "linux-standard" {
		t.Errorf("worker-a runner = %q, want linux-standard", a.Runner)
	}

	b := workers["worker-b"].Effective
	if b.Engine != "deepseek" || b.Model != "default-model" || b.TaskClass != "factory-class" || b.Complexity != "medium" {
		t.Errorf("worker-b inheritance mismatch: %+v", b)
	}
	if b.BudgetMaxUsd != 0 || b.Isolation != "gvisor" || !b.EgressBroker {
		t.Errorf("worker-b budget/isolation/egress = %v/%q/%v (worker budget must replace whole object)", b.BudgetMaxUsd, b.Isolation, b.EgressBroker)
	}

	c := workers["worker-c"].Effective
	if c.Engine != "codex" || c.Model != "default-model" || c.ReasoningLevel != "low" || c.Isolation != "gvisor" || c.BudgetMaxUsd != 2.5 {
		t.Errorf("worker-c inheritance mismatch: %+v", c)
	}
}

func TestConfigObjectAndListReplaceWhole(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  x-aegis:
    runnerLabels: [gpu, inherited]
    egressBroker: { enforceNetworkPolicy: true }
    budget: { maxRunsPerTask: 4 }
x-aegis:
  isolation: gvisor
  egressBroker: { enabled: true }
  budget: { maxUsdPerTask: 9 }
  taskClass: fac-class
`,
		"workers/w1/worker.md": testWorkerMD("x-aegis:\n  isolation: container\n  runnerLabels: [linux, docker]", "w1"),
		"workers/w2/worker.md": testWorkerMD("x-aegis:\n  runnerLabels: []", "w2"),
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	w1 := workers["w1"].Effective
	if w1.Isolation != IsolationContainer {
		t.Errorf("w1 isolation = %q, want container (explicit lower-level scalar overrides)", w1.Isolation)
	}
	if strings.Join(w1.RunnerLabels, ",") != "linux,docker" {
		t.Errorf("w1 runnerLabels = %v, want replaced list [linux docker]", w1.RunnerLabels)
	}
	if w1.EgressBroker {
		t.Errorf("w1 egressBroker = true, want false: lower object without enabled replaces whole object")
	}
	if w1.BudgetMaxUsd != 0 {
		t.Errorf("w1 budget = %v, want 0: lower budget object replaced the factory one", w1.BudgetMaxUsd)
	}
	w2 := workers["w2"].Effective
	if len(w2.RunnerLabels) != 0 {
		t.Errorf("w2 runnerLabels = %v, want empty list replacement", w2.RunnerLabels)
	}
	if w2.Isolation != IsolationGVisor {
		t.Errorf("w2 isolation = %q, want inherited gvisor", w2.Isolation)
	}
	if w2.BudgetMaxUsd != 0 || w2.EgressBroker {
		t.Errorf("w2 budget/egress = %v/%v, want 0/false", w2.BudgetMaxUsd, w2.EgressBroker)
	}
}

func TestConfigEnginePrecedenceAndHarnessAlias(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  harness:
    type: claude-code
    model: defaults-harness-model
  x-aegis:
    model: xaegis-default-model
x-aegis:
  engine: codex
`,
		"workers/plain/worker.md":         testWorkerMD("workerRole: implement", "plain body"),
		"workers/harness-alias/worker.md": testWorkerMD("workerRole: implement\nharness:\n  type: claude-code\n  model: h-model", "body"),
		"workers/codex-alias/worker.md":   testWorkerMD("workerRole: implement\nharness:\n  type: codex\n  model: gpt-5.3-codex", "body"),
		"workers/xaegis-engine/worker.md": testWorkerMD("workerRole: implement\nx-aegis:\n  engine: deepseek", "body"),
		"workers/core-model/worker.md":    testWorkerMD("workerRole: implement\nmodel: core-model", "body"),
		"workers/router-model/worker.md":  testWorkerMD("workerRole: implement\nx-aegis:\n  model: router:by-task", "body"),
		"workers/mock-engine/worker.md":   testWorkerMD("workerRole: implement\nx-aegis:\n  engine: mock", "body"),
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	cases := []struct {
		worker, engine, model, router string
	}{
		{"plain", "codex", "xaegis-default-model", ""},         // x-aegis.model (defaults) beats harness.model
		{"harness-alias", "codex", "xaegis-default-model", ""}, // cross-level x-aegis.engine beats harness.type
		{"codex-alias", "codex", "xaegis-default-model", ""},
		{"xaegis-engine", "deepseek", "xaegis-default-model", ""},
		{"core-model", "codex", "xaegis-default-model", ""}, // x-aegis.model beats core model
		{"router-model", "codex", "router:by-task", "by-task"},
		{"mock-engine", "mock", "xaegis-default-model", ""},
	}
	for _, tc := range cases {
		eff := workers[tc.worker].Effective
		if eff.Engine != tc.engine || eff.Model != tc.model || eff.Router != tc.router {
			t.Errorf("%s: engine/model/router = %q/%q/%q, want %q/%q/%q", tc.worker, eff.Engine, eff.Model, eff.Router, tc.engine, tc.model, tc.router)
		}
	}
}

func TestConfigDefaultsAndAliasesWithoutXAegis(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  model: defaults-core-model
`,
		"workers/inherit/worker.md":      testWorkerMD("workerRole: implement\nharness:\n  type: claude-code\n  model: h-model", "body"),
		"workers/own/worker.md":          testWorkerMD("workerRole: implement\nmodel: own-core-model", "body"),
		"workers/only-harness/worker.md": testWorkerMD("workerRole: implement\nharness:\n  type: codex\n  reasoningLevel: high", "body"),
	})
	factoryLayer, defaults, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	if !reflect.DeepEqual(factoryLayer, ConfigLayer{}) || !reflect.DeepEqual(defaults, ConfigLayer{}) {
		t.Errorf("expected empty declared layers without x-aegis, got %+v / %+v", factoryLayer, defaults)
	}
	inh := workers["inherit"].Effective
	if inh.Engine != EngineClaude || inh.Model != "h-model" || inh.Profile != "" || inh.Isolation != IsolationContainer || inh.EgressBroker {
		t.Errorf("inherit: unexpected effective config %+v", inh)
	}
	own := workers["own"].Effective
	if own.Engine != EngineClaude || own.Model != "own-core-model" {
		t.Errorf("own: engine/model = %q/%q, want claude/own-core-model", own.Engine, own.Model)
	}
	oh := workers["only-harness"].Effective
	if oh.Engine != EngineCodex || oh.Model != "defaults-core-model" || oh.ReasoningLevel != "high" {
		t.Errorf("only-harness: engine/model/reasoning = %q/%q/%q, want codex/defaults-core-model/high", oh.Engine, oh.Model, oh.ReasoningLevel)
	}
}

func TestConfigHarnessUnknownAndUnknownEngine(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
x-aegis: {}
`,
		"workers/gemini/worker.md": testWorkerMD("harness:\n  type: gemini\n  model: gemini-pro", "g"),
		"workers/oz/worker.md":     testWorkerMD("harness:\n  type: oz\n  model: m", "o"),
	})
	_, _, _, err := LoadConfigLayers(snap)
	expectCode(t, err, ErrHarnessUnsupported)

	snapBadEngine := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
x-aegis: {}
`,
		"workers/bad/worker.md": testWorkerMD("x-aegis:\n  engine: bogus", "b"),
	})
	_, _, _, err = LoadConfigLayers(snapBadEngine)
	expectCode(t, err, "E0520_ENGINE_OR_PROFILE_UNKNOWN")
}

func TestConfigRoleDefaultProfile(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
`,
		"workers/rev/worker.md":    testWorkerMD("workerRole: review", "r"),
		"workers/ver/worker.md":    testWorkerMD("workerRole: verify", "v"),
		"workers/impl/worker.md":   testWorkerMD("workerRole: implement", "i"),
		"workers/tri/worker.md":    testWorkerMD("workerRole: triage", "t"),
		"workers/custom/worker.md": testWorkerMD("description: custom role", "c"),
		"workers/ro/worker.md":     testWorkerMD("workerRole: implement\nx-aegis:\n  profile: readonly", "ro"),
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	want := map[string]string{
		"rev": "readonly", "ver": "readonly", "impl": "", "tri": "", "custom": "", "ro": "readonly",
	}
	for name, wantProfile := range want {
		eff := workers[name].Effective
		if eff.Profile != wantProfile {
			t.Errorf("%s: profile = %q, want %q", name, eff.Profile, wantProfile)
		}
	}
	if workers["custom"].Effective.WorkerRole != "custom" {
		t.Errorf("custom role default = %q, want custom", workers["custom"].Effective.WorkerRole)
	}

	snapBadProfile := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
`,
		"workers/bad/worker.md": testWorkerMD("workerRole: implement\nx-aegis:\n  profile: unrestricted", "b"),
	})
	_, _, _, err = LoadConfigLayers(snapBadProfile)
	expectCode(t, err, "E0520_ENGINE_OR_PROFILE_UNKNOWN")

	snapFactoryProfile := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
x-aegis:
  profile: readonly
`,
		"workers/impl/worker.md": testWorkerMD("workerRole: implement", "i"),
	})
	_, _, workers, err = LoadConfigLayers(snapFactoryProfile)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	if workers["impl"].Effective.Profile != "readonly" {
		t.Errorf("factory profile inheritance failed: %q", workers["impl"].Effective.Profile)
	}
}

func TestConfigIsolationAndHooks(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
`,
		"workers/default/worker.md": testWorkerMD("workerRole: implement", "d"),
		"workers/gvisor/worker.md":  testWorkerMD("x-aegis:\n  isolation: gvisor", "g"),
		"workers/microvm/worker.md": testWorkerMD("x-aegis:\n  isolation: microvm", "m"),
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	if workers["default"].Effective.Isolation != IsolationContainer {
		t.Errorf("default isolation = %q, want container", workers["default"].Effective.Isolation)
	}
	if workers["gvisor"].Effective.Isolation != IsolationGVisor || workers["microvm"].Effective.Isolation != IsolationMicroVM {
		t.Errorf("isolation values not preserved: %+v / %+v", workers["gvisor"].Effective.Isolation, workers["microvm"].Effective.Isolation)
	}

	snapBadIso := testSnap(map[string]string{
		"factory.yaml":          "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\n",
		"workers/bad/worker.md": testWorkerMD("x-aegis:\n  isolation: docker", "b"),
	})
	_, _, _, err = LoadConfigLayers(snapBadIso)
	if err == nil {
		t.Fatalf("expected error for invalid isolation")
	}

	snapWorkerHooks := testSnap(map[string]string{
		"factory.yaml":        "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\n",
		"workers/h/worker.md": testWorkerMD("hooks:\n  - format: claude\n    path: hooks/check.sh", "h"),
	})
	_, _, _, err = LoadConfigLayers(snapWorkerHooks)
	expectCode(t, err, ErrHooksUnsupported)

	snapDefaultsHooks := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  hooks:
    - format: claude
      path: hooks/check.sh
`,
		"workers/h/worker.md": testWorkerMD("workerRole: implement", "h"),
	})
	_, _, _, err = LoadConfigLayers(snapDefaultsHooks)
	expectCode(t, err, ErrHooksUnsupported)
}

func TestConfigAuthSecretForwardable(t *testing.T) {
	factory := "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\n"
	valid := testSnap(map[string]string{
		"factory.yaml": factory,
		"workers/claude/worker.md": testWorkerMD(
			"secrets: [ANTHROPIC_API_KEY]\nharness:\n  type: claude-code\n  model: claude-sonnet-4-6\n  auth: { source: secret, secretName: ANTHROPIC_API_KEY }", "c"),
		"workers/codex/worker.md": testWorkerMD(
			"secrets: [OPENAI_API_KEY]\nharness:\n  type: codex\n  model: gpt-5.3-codex\n  auth: { source: secret, secretName: OPENAI_API_KEY }", "x"),
		"workers/deepseek/worker.md": testWorkerMD(
			"secrets: [DEEPSEEK_API_KEY]\nx-aegis: { engine: deepseek }\nharness:\n  model: deepseek-chat\n  auth: { source: secret, secretName: DEEPSEEK_API_KEY }", "d"),
		"workers/env/worker.md": testWorkerMD(
			"harness:\n  type: claude-code\n  model: m\n  auth: { source: environment }", "e"),
	})
	_, _, workers, err := LoadConfigLayers(valid)
	if err != nil {
		t.Fatalf("valid auth rejected: %v", err)
	}
	if got := workers["claude"].Effective.Secrets; len(got) != 1 || got[0] != "ANTHROPIC_API_KEY" {
		t.Errorf("claude secrets = %v, want names only [ANTHROPIC_API_KEY]", got)
	}
	if workers["deepseek"].Effective.Engine != EngineDeepSeek {
		t.Errorf("deepseek worker engine = %q", workers["deepseek"].Effective.Engine)
	}
	// EffectiveConfig is JSON-serialisable and never carries auth material or values.
	b, _ := json.Marshal(workers["claude"].Effective)
	for _, forbidden := range []string{"secretName", "\"auth\"", "sk-ant-", "value"} {
		if strings.Contains(string(b), forbidden) {
			t.Errorf("effective config JSON leaked %q: %s", forbidden, string(b))
		}
	}

	cases := []struct {
		name string
		md   string
	}{
		{"not-declared", "secrets: [OTHER_SECRET]\nharness:\n  type: claude-code\n  model: m\n  auth: { source: secret, secretName: ANTHROPIC_API_KEY }"},
		{"wrong-engine-env", "secrets: [OPENAI_API_KEY]\nharness:\n  type: claude-code\n  model: m\n  auth: { source: secret, secretName: OPENAI_API_KEY }"},
		{"engine-no-authenv", "secrets: [ANTHROPIC_API_KEY]\nx-aegis: { engine: mock }\nharness:\n  model: m\n  auth: { source: secret, secretName: ANTHROPIC_API_KEY }"},
		{"missing-secret-name", "secrets: [ANTHROPIC_API_KEY]\nharness:\n  type: claude-code\n  model: m\n  auth: { source: secret }"},
		{"no-secrets", "harness:\n  type: claude-code\n  model: m\n  auth: { source: secret, secretName: ANTHROPIC_API_KEY }"},
		{"bad-source", "secrets: [ANTHROPIC_API_KEY]\nharness:\n  type: claude-code\n  model: m\n  auth: { source: vault, secretName: ANTHROPIC_API_KEY }"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnap(map[string]string{
				"factory.yaml":        factory,
				"workers/w/worker.md": testWorkerMD(tc.md, "body"),
			})
			_, _, _, err := LoadConfigLayers(snap)
			expectCode(t, err, ErrAuthSecretNotForwardable)
		})
	}

	// workerDefaults.auth is inherited by workers that do not override it.
	inherited := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  secrets: [ANTHROPIC_API_KEY]
  harness:
    type: claude-code
    model: claude-sonnet-4-6
    auth: { source: secret, secretName: ANTHROPIC_API_KEY }
`,
		"workers/w/worker.md": testWorkerMD("workerRole: implement", "body"),
	})
	if _, _, _, err := LoadConfigLayers(inherited); err != nil {
		t.Fatalf("inherited defaults auth should be valid: %v", err)
	}
	cleared := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  secrets: [ANTHROPIC_API_KEY]
  harness:
    type: claude-code
    model: claude-sonnet-4-6
    auth: { source: secret, secretName: ANTHROPIC_API_KEY }
`,
		"workers/w/worker.md": testWorkerMD("secrets: []", "body"),
	})
	_, _, _, err = LoadConfigLayers(cleared)
	expectCode(t, err, ErrAuthSecretNotForwardable)
}

func TestConfigInstructionsSourceSHAAndCoreFields(t *testing.T) {
	fm := "description: Implements scoped changes.\nworkerRole: implement\nrunner: linux-standard\nsecrets: [ANTHROPIC_API_KEY]\nmcpServers:\n  zeta:\n    url: https://mcp.internal/zeta\n  alpha:\n    url: https://mcp.internal/alpha\nrequiredRepos:\n  - owner: acme\n    name: repo"
	body := "# Worker\n\nKeep <aegis-output> verbatim — unicode ✓\n\nTrailing line."
	content := testWorkerMD(fm, body)
	snap := testSnap(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: test-factory
repositories: []
workerDefaults:
  mcpServers:
    beta:
      url: https://mcp.internal/beta
`,
		"workers/task-worker/worker.md": content,
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	rw := workers["task-worker"]
	if rw.Instructions != body {
		t.Errorf("instructions not verbatim:\n got %q\nwant %q", rw.Instructions, body)
	}
	if rw.Effective.Instructions != body {
		t.Errorf("effective instructions mismatch")
	}
	sum := sha256.Sum256([]byte(content))
	if want := hex.EncodeToString(sum[:]); rw.SourceSHA256 != want {
		t.Errorf("SourceSHA256 = %q, want %q", rw.SourceSHA256, want)
	}
	eff := rw.Effective
	if eff.WorkerName != "task-worker" || eff.WorkerRole != "implement" || eff.Description != "Implements scoped changes." {
		t.Errorf("identity fields mismatch: %+v", eff)
	}
	if eff.Runner != "linux-standard" || len(eff.Secrets) != 1 || eff.Secrets[0] != "ANTHROPIC_API_KEY" {
		t.Errorf("runner/secrets mismatch: %+v", eff)
	}
	if strings.Join(eff.MCPServers, ",") != "alpha,beta,zeta" {
		t.Errorf("mcpServers = %v, want sorted [alpha beta zeta]", eff.MCPServers)
	}
	if len(eff.RequiredRepos) != 1 {
		t.Errorf("requiredRepos = %v, want 1 entry", eff.RequiredRepos)
	}
}

func TestConfigSnapshotErrors(t *testing.T) {
	if _, _, _, err := LoadConfigLayers(definition.Snapshot{}); err == nil {
		t.Fatalf("expected error for empty snapshot")
	}
	bad := testSnap(map[string]string{
		"workers/no-factory/worker.md": testWorkerMD("workerRole: implement", "x"),
	})
	if _, _, _, err := LoadConfigLayers(bad); err == nil {
		t.Fatalf("expected error for snapshot without factory.yaml")
	}
}

func TestConfigReadonlyAfterRouterEngineDoesNotMutateEffective(t *testing.T) {
	// Config resolution reports the pre-router engine; a router target that
	// selects an engine without tool restriction is rejected by Service.Prepare
	// (readonlyCapable), not silently downgraded here.
	snap := testSnap(map[string]string{
		"factory.yaml":               "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\n",
		"workers/reviewer/worker.md": testWorkerMD("workerRole: review\nx-aegis:\n  model: router:by-task", "review body"),
	})
	_, _, workers, err := LoadConfigLayers(snap)
	if err != nil {
		t.Fatalf("LoadConfigLayers: %v", err)
	}
	eff := workers["reviewer"].Effective
	if eff.Profile != "readonly" || eff.Engine != EngineClaude || eff.Router != "by-task" {
		t.Errorf("reviewer effective = %+v", eff)
	}
}
