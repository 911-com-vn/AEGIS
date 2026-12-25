package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
)

// Error codes emitted by the T2-T5 resolver in addition to the RuntimeError
// constants in types.go (F17 §11).
const (
	errEngineOrProfileUnknown = "E0520_ENGINE_OR_PROFILE_UNKNOWN"
	errExtensionShape         = "E0304_EXTENSION_SHAPE"
	errRefRouterMissing       = "E0409_REF_ROUTER_MISSING"
)

func runtimeErrorf(code, format string, args ...any) *RuntimeError {
	return &RuntimeError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// parseSnapshotTree runs the F15 parser over the pinned snapshot files and
// refuses snapshots with error diagnostics. Warnings (e.g. unknown paths) do
// not block runtime resolution.
func parseSnapshotTree(snap definition.Snapshot) (*definition.Tree, error) {
	if len(snap.Files) == 0 {
		return nil, runtimeErrorf(ErrSnapshotMissing, "definition snapshot has no files")
	}
	tree, diags := definition.Parse(snap.Files)
	if tree == nil {
		return nil, runtimeErrorf(ErrSnapshotMissing, "definition snapshot could not be parsed")
	}
	var errs []string
	for _, d := range diags {
		if d.Severity == definition.SeverityError {
			errs = append(errs, d.String())
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("definition snapshot invalid: %s", strings.Join(errs, "; "))
	}
	return tree, nil
}

// configDecl is one declared x-aegis layer plus the presence bits needed to
// apply object/list replacement (W2: a lower-level object or list replaces the
// whole inherited value, it never deep-merges).
type configDecl struct {
	ConfigLayer
	hasBudget       bool
	hasEgress       bool
	hasRunnerLabels bool
}

func (d configDecl) public() ConfigLayer {
	out := d.ConfigLayer
	if d.RunnerLabels != nil {
		out.RunnerLabels = append([]string{}, d.RunnerLabels...)
	}
	if d.EgressBroker != nil {
		b := *d.EgressBroker
		out.EgressBroker = &b
	}
	return out
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

// parseConfigDecl parses the declared keys of one x-aegis map. Unknown keys
// are left to the F15 validator; only the keys owned by F17 are interpreted.
func parseConfigDecl(raw map[string]any) (configDecl, error) {
	var d configDecl
	if len(raw) == 0 {
		return d, nil
	}
	str := func(key string) (string, error) {
		v, ok := raw[key]
		if !ok {
			return "", nil
		}
		s, ok := v.(string)
		if !ok {
			return "", runtimeErrorf(errExtensionShape, "x-aegis.%s must be a string", key)
		}
		return strings.TrimSpace(s), nil
	}
	var err error
	if d.Engine, err = str("engine"); err != nil {
		return d, err
	}
	if d.Model, err = str("model"); err != nil {
		return d, err
	}
	if d.Profile, err = str("profile"); err != nil {
		return d, err
	}
	if d.Isolation, err = str("isolation"); err != nil {
		return d, err
	}
	if d.ReasoningLevel, err = str("reasoningLevel"); err != nil {
		return d, err
	}
	if d.TaskClass, err = str("taskClass"); err != nil {
		return d, err
	}
	if d.Complexity, err = str("complexity"); err != nil {
		return d, err
	}

	if v, ok := raw["budget"]; ok {
		d.hasBudget = true
		if v != nil {
			m, ok := v.(map[string]any)
			if !ok {
				return d, runtimeErrorf(errExtensionShape, "x-aegis.budget must be an object")
			}
			if mv, exists := m["maxUsdPerTask"]; exists {
				f, ok := toFloat64(mv)
				if !ok {
					return d, runtimeErrorf(errExtensionShape, "x-aegis.budget.maxUsdPerTask must be a number")
				}
				d.BudgetMaxUsd = f
				d.HasBudgetMaxUsd = true
			}
		}
	}

	if v, ok := raw["egressBroker"]; ok {
		d.hasEgress = true
		enabled := false
		switch t := v.(type) {
		case nil:
			// declared as null => replaces inherited object with {enabled: false}
		case bool:
			enabled = t
		case map[string]any:
			if ev, exists := t["enabled"]; exists && ev != nil {
				b, ok := ev.(bool)
				if !ok {
					return d, runtimeErrorf(errExtensionShape, "x-aegis.egressBroker.enabled must be a boolean")
				}
				enabled = b
			}
		default:
			return d, runtimeErrorf(errExtensionShape, "x-aegis.egressBroker must be an object or boolean")
		}
		d.EgressBroker = &enabled
	}

	if v, ok := raw["runnerLabels"]; ok {
		d.hasRunnerLabels = true
		labels := make([]string, 0)
		switch t := v.(type) {
		case nil:
		case []any:
			for _, item := range t {
				s, ok := item.(string)
				if !ok {
					return d, runtimeErrorf(errExtensionShape, "x-aegis.runnerLabels must be an array of strings")
				}
				labels = append(labels, s)
			}
		case []string:
			labels = append(labels, t...)
		default:
			return d, runtimeErrorf(errExtensionShape, "x-aegis.runnerLabels must be an array of strings")
		}
		d.RunnerLabels = labels
	}
	return d, nil
}

// mergeConfigDecl overlays next on base key-by-key. Scalars inherit when next
// does not declare them; budget, egressBroker and runnerLabels are replaced
// whole when next declares them.
func mergeConfigDecl(base, next configDecl) configDecl {
	if next.Engine != "" {
		base.Engine = next.Engine
	}
	if next.Model != "" {
		base.Model = next.Model
	}
	if next.Profile != "" {
		base.Profile = next.Profile
	}
	if next.Isolation != "" {
		base.Isolation = next.Isolation
	}
	if next.ReasoningLevel != "" {
		base.ReasoningLevel = next.ReasoningLevel
	}
	if next.TaskClass != "" {
		base.TaskClass = next.TaskClass
	}
	if next.Complexity != "" {
		base.Complexity = next.Complexity
	}
	if next.hasRunnerLabels {
		base.RunnerLabels = append([]string{}, next.RunnerLabels...)
		base.hasRunnerLabels = true
	}
	if next.hasEgress {
		base.EgressBroker = next.EgressBroker
		base.hasEgress = true
	}
	if next.hasBudget {
		base.hasBudget = true
		base.BudgetMaxUsd = next.BudgetMaxUsd
		base.HasBudgetMaxUsd = next.HasBudgetMaxUsd
	}
	return base
}

// engineFromHarnessType maps OFS harness.type to an AEGIS engine id (§3.4).
func engineFromHarnessType(t string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "claude-code", "claude":
		return EngineClaude, nil
	case "codex":
		return EngineCodex, nil
	default:
		return "", runtimeErrorf(ErrHarnessUnsupported,
			"harness.type %q is not supported; set x-aegis.engine to choose an AEGIS engine", t)
	}
}

// engineAuthEnv mirrors authEnvFor(engine) in
// node-daemon/executors/engine_matrix.mjs (R6). Only these env names may carry
// credentials into a worker for the given engine.
var engineAuthEnv = map[string]map[string]bool{
	EngineClaude: {
		"ANTHROPIC_API_KEY":    true,
		"ANTHROPIC_AUTH_TOKEN": true,
		"ANTHROPIC_BASE_URL":   true,
		"ANTHROPIC_MODEL":      true,
	},
	EngineCodex: {
		"OPENAI_API_KEY":  true,
		"CODEX_API_KEY":   true,
		"OPENAI_BASE_URL": true,
	},
	EngineDeepSeek: {
		"DEEPSEEK_API_KEY":  true,
		"DEEPSEEK_BASE_URL": true,
		"DEEPSEEK_MODEL":    true,
	},
	EngineAgy:      {},
	EngineQoderCLI: {},
	EngineACP:      {},
	EngineMock:     {},
}

// mergeHarness applies the sparse OFS harnessOverride (worker.Harness) on top
// of the workerDefaults harness defaults.
func mergeHarness(defaults, override *definition.HarnessConfig) *definition.HarnessConfig {
	if defaults == nil && override == nil {
		return nil
	}
	out := &definition.HarnessConfig{}
	if defaults != nil {
		*out = *defaults
	}
	if override != nil {
		if strings.TrimSpace(override.Type) != "" {
			out.Type = override.Type
		}
		if override.Model != "" {
			out.Model = override.Model
		}
		if override.ReasoningLevel != "" {
			out.ReasoningLevel = override.ReasoningLevel
		}
		if override.Auth != nil {
			out.Auth = override.Auth
		}
	}
	return out
}

func stringInSlice(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// validateHarnessAuth enforces §8.2: a secret-backed harness.auth.secretName
// must be both declared in the worker's secrets and forwardable by the final
// engine's authEnv allowlist. Secret values never enter the effective config.
func validateHarnessAuth(h *definition.HarnessConfig, workerSecrets []string, engine, workerName string) error {
	if h == nil || h.Auth == nil {
		return nil
	}
	m, ok := h.Auth.(map[string]any)
	if !ok {
		return runtimeErrorf(ErrAuthSecretNotForwardable,
			"worker %q: harness.auth must be an object", workerName)
	}
	source, _ := m["source"].(string)
	source = strings.TrimSpace(source)
	switch source {
	case "environment":
		return nil
	case "secret":
		secretName, _ := m["secretName"].(string)
		secretName = strings.TrimSpace(secretName)
		if secretName == "" {
			return runtimeErrorf(ErrAuthSecretNotForwardable,
				"worker %q: harness.auth.secretName is required when source is secret", workerName)
		}
		if !stringInSlice(workerSecrets, secretName) {
			return runtimeErrorf(ErrAuthSecretNotForwardable,
				"worker %q: auth secret %q is not declared in worker secrets", workerName, secretName)
		}
		if !engineAuthEnv[engine][secretName] {
			return runtimeErrorf(ErrAuthSecretNotForwardable,
				"worker %q: secret %q is not forwardable for engine %q (not in authEnv)", workerName, secretName, engine)
		}
		return nil
	default:
		return runtimeErrorf(ErrAuthSecretNotForwardable,
			"worker %q: unsupported harness.auth.source %q", workerName, source)
	}
}

func sourceFileSHA256(tree *definition.Tree, path string) string {
	for _, f := range tree.Files {
		if f.Path == path {
			sum := sha256.Sum256([]byte(f.Content))
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}

func mcpServerDefs(factory map[string]definition.MCPServerEntry, wd *definition.WorkerDefaults, w definition.Worker) map[string]definition.MCPServerEntry {
	out := map[string]definition.MCPServerEntry{}
	copyInto := func(src map[string]definition.MCPServerEntry) {
		for k, v := range src {
			name := strings.TrimSpace(k)
			if name == "" {
				continue
			}
			out[name] = v
		}
	}
	copyInto(factory)
	if wd != nil {
		copyInto(wd.MCPServers)
	}
	copyInto(w.MCPServers)
	if len(out) == 0 {
		return nil
	}
	return out
}

func mcpServerNames(defs map[string]definition.MCPServerEntry) []string {
	if len(defs) == 0 {
		return nil
	}
	out := make([]string, 0, len(defs))
	for k := range defs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// NormalizeMCPServerDefs converts factory MCPServerEntry definitions into the
// JSON-ready map shape expected by node-daemon (mcp_adapter.mjs / claude_staging.mjs /
// codex_staging.mjs). Entries with neither command nor url are dropped.
func NormalizeMCPServerDefs(defs map[string]definition.MCPServerEntry) map[string]any {
	if len(defs) == 0 {
		return nil
	}
	out := make(map[string]any, len(defs))
	for name, entry := range defs {
		name = strings.TrimSpace(name)
		cmd := strings.TrimSpace(entry.Command)
		url := strings.TrimSpace(entry.URL)
		if name == "" || (cmd == "" && url == "") {
			continue
		}
		transport := "stdio"
		if url != "" && cmd == "" {
			transport = "http"
		}
		spec := map[string]any{
			"name":      name,
			"transport": transport,
			"enabled":   true,
		}
		if cmd != "" {
			spec["command"] = cmd
			if len(entry.Args) > 0 {
				spec["args"] = append([]string(nil), entry.Args...)
			}
			if len(entry.Env) > 0 {
				envCopy := make(map[string]string, len(entry.Env))
				for k, v := range entry.Env {
					envCopy[k] = v
				}
				spec["env"] = envCopy
			}
		} else {
			spec["url"] = url
			if len(entry.Headers) > 0 {
				hdrCopy := make(map[string]string, len(entry.Headers))
				for k, v := range entry.Headers {
					hdrCopy[k] = v
				}
				spec["headers"] = hdrCopy
			}
		}
		out[name] = spec
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveWorkerMCPDefs derives the effective merged MCP server map for workerName
// directly from the pinned F15 snapshot (worker.md > workerDefaults > factory.yaml).
// Secrets are never stored in worker_snapshots JSON; callers derive them at dispatch time.
func ResolveWorkerMCPDefs(snap definition.Snapshot, workerName string) map[string]definition.MCPServerEntry {
	tree, err := parseSnapshotTree(snap)
	if err != nil {
		return nil
	}
	wd := tree.Factory.WorkerDefaults
	if wd == nil {
		wd = tree.Factory.AgentDefaults
	}
	w, ok := tree.Workers[workerName]
	if !ok {
		return mcpServerDefs(tree.Factory.MCPServers, wd, definition.Worker{})
	}
	return mcpServerDefs(tree.Factory.MCPServers, wd, w)
}

func resolveWorkerConfig(tree *definition.Tree, wd *definition.WorkerDefaults, w definition.Worker, merged configDecl) (ResolvedWorker, error) {
	name := w.Name
	role := w.WorkerRole
	if role == "" {
		role = "custom"
	}
	h := mergeHarness(harnessOf(wd), w.Harness)

	// Engine precedence (§7): merged x-aegis.engine > harness.type alias >
	// DEFAULT_ENGINE. Cross-level x-aegis always beats core harness.
	engine := merged.Engine
	if engine == "" && h != nil && strings.TrimSpace(h.Type) != "" {
		alias, err := engineFromHarnessType(h.Type)
		if err != nil {
			return ResolvedWorker{}, err
		}
		engine = alias
	}
	if engine == "" {
		engine = DefaultEngine
	}
	if !ValidEngine(engine) {
		return ResolvedWorker{}, runtimeErrorf(errEngineOrProfileUnknown,
			"worker %q: engine %q is not in the engine matrix", name, engine)
	}

	// Profile precedence (§7): x-aegis.profile > role default (review/verify
	// default to readonly, W8); v1 only accepts "readonly" or unset.
	profile := merged.Profile
	if profile != "" && profile != "readonly" {
		return ResolvedWorker{}, runtimeErrorf(errEngineOrProfileUnknown,
			"worker %q: profile %q is not supported (v1 allows only readonly)", name, profile)
	}
	if profile == "" && (strings.EqualFold(role, "review") || strings.EqualFold(role, "verify")) {
		profile = "readonly"
	}

	// Model precedence (§7): x-aegis.model > harness.model > core model >
	// engine default (empty string).
	coreModel := w.Model
	if coreModel == "" && wd != nil {
		coreModel = wd.Model
	}
	model := strings.TrimSpace(merged.Model)
	if model == "" && h != nil {
		model = strings.TrimSpace(h.Model)
	}
	if model == "" {
		model = strings.TrimSpace(coreModel)
	}
	routerSlug := ""
	if strings.HasPrefix(model, "router:") {
		routerSlug = strings.TrimPrefix(model, "router:")
	}

	reasoning := strings.TrimSpace(merged.ReasoningLevel)
	if reasoning == "" && h != nil {
		reasoning = strings.TrimSpace(h.ReasoningLevel)
	}

	isolation := merged.Isolation
	if isolation == "" {
		isolation = IsolationContainer
	}
	switch isolation {
	case IsolationContainer, IsolationGVisor, IsolationMicroVM:
	default:
		return ResolvedWorker{}, runtimeErrorf(errExtensionShape,
			"worker %q: x-aegis.isolation %q must be container, gvisor or microvm", name, isolation)
	}

	egress := merged.EgressBroker != nil && *merged.EgressBroker

	var secrets []string
	if w.Secrets != nil {
		secrets = append([]string{}, w.Secrets...)
	} else if wd != nil && wd.Secrets != nil {
		secrets = append([]string{}, wd.Secrets...)
	}

	if err := validateHarnessAuth(h, secrets, engine, name); err != nil {
		return ResolvedWorker{}, err
	}

	runner := w.Runner
	if runner == "" && wd != nil {
		runner = wd.Runner
	}

	var repos []any
	for _, r := range w.RequiredRepos {
		repos = append(repos, r)
	}

	budget := 0.0
	if merged.HasBudgetMaxUsd {
		budget = merged.BudgetMaxUsd
	}

	mergedMCP := mcpServerDefs(tree.Factory.MCPServers, wd, w)
	eff := EffectiveConfig{
		WorkerName:     name,
		WorkerRole:     role,
		Description:    w.Description,
		Engine:         engine,
		Model:          model,
		ReasoningLevel: reasoning,
		Profile:        profile,
		Isolation:      isolation,
		EgressBroker:   egress,
		Runner:         runner,
		TaskClass:      merged.TaskClass,
		Complexity:     merged.Complexity,
		BudgetMaxUsd:   budget,
		Secrets:        secrets,
		MCPServers:     mcpServerNames(mergedMCP),
		MCPServerDefs:  mergedMCP,
		RequiredRepos:  repos,
		Router:         routerSlug,
		Instructions:   w.Body,
	}
	if merged.RunnerLabels != nil {
		eff.RunnerLabels = append([]string{}, merged.RunnerLabels...)
	}

	return ResolvedWorker{
		Effective:    eff,
		Instructions: w.Body,
		SourceSHA256: sourceFileSHA256(tree, w.Path),
	}, nil
}

func harnessOf(wd *definition.WorkerDefaults) *definition.HarnessConfig {
	if wd == nil {
		return nil
	}
	return wd.Harness
}

// loadConfigLayers resolves every worker in the pinned F15 snapshot (§2 W2,
// §3.3, §7, §8.2). factoryLayer and defaults are the declared x-aegis layers
// of factory.yaml and workerDefaults; each worker receives factory -> defaults
// -> worker key-by-key inheritance with object/list replacement.
func loadConfigLayers(snap definition.Snapshot) (factoryLayer ConfigLayer, defaults ConfigLayer, workers map[string]ResolvedWorker, err error) {
	tree, err := parseSnapshotTree(snap)
	if err != nil {
		return ConfigLayer{}, ConfigLayer{}, nil, err
	}

	factoryDecl, err := parseConfigDecl(tree.Factory.XAegis)
	if err != nil {
		return ConfigLayer{}, ConfigLayer{}, nil, err
	}
	wd := tree.Factory.WorkerDefaults
	if wd == nil {
		// Deprecated OFS alias; F15 rejects declaring both at once.
		wd = tree.Factory.AgentDefaults
	}
	if wd != nil && len(wd.Hooks) > 0 {
		return ConfigLayer{}, ConfigLayer{}, nil, runtimeErrorf(ErrHooksUnsupported,
			"workerDefaults.hooks is not supported: AEGIS has no hook runtime (OFS unsupported capability)")
	}
	var defaultsDecl configDecl
	if wd != nil {
		defaultsDecl, err = parseConfigDecl(wd.XAegis)
		if err != nil {
			return ConfigLayer{}, ConfigLayer{}, nil, err
		}
	}

	base := mergeConfigDecl(factoryDecl, defaultsDecl)
	workers = make(map[string]ResolvedWorker, len(tree.Workers))
	names := make([]string, 0, len(tree.Workers))
	for name := range tree.Workers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w := tree.Workers[name]
		if len(w.Hooks) > 0 {
			return ConfigLayer{}, ConfigLayer{}, nil, runtimeErrorf(ErrHooksUnsupported,
				"worker %q declares hooks, which AEGIS cannot enforce (OFS unsupported capability)", name)
		}
		workerDecl, perr := parseConfigDecl(w.XAegis)
		if perr != nil {
			return ConfigLayer{}, ConfigLayer{}, nil, perr
		}
		merged := mergeConfigDecl(base, workerDecl)
		rw, rerr := resolveWorkerConfig(tree, wd, w, merged)
		if rerr != nil {
			return ConfigLayer{}, ConfigLayer{}, nil, rerr
		}
		workers[name] = rw
	}
	return factoryDecl.public(), defaultsDecl.public(), workers, nil
}
