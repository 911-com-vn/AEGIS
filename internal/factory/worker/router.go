package worker

import (
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/aegis/aegis/internal/factory/definition"
)

// routerConfig is the validated runtime form of routers/<slug>.yaml.
type routerConfig struct {
	spec        RouterSpec
	routingList []map[string]any  // type: prompt routing hints
	routingMap  map[string]string // type: complexity easy/medium/hard -> model
}

func validReasoningLevel(s string) bool {
	switch s {
	case "low", "medium", "high":
		return true
	default:
		return false
	}
}

// isConcreteTarget rejects chained router targets and "auto" (§7 step 4).
// W16 "tier:<slug>" is a concrete alias resolved via AEGIS_MODEL_TIERS, not a
// router chain; the slug format is validated on resolution.
func isConcreteTarget(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" || m == "auto" || strings.HasPrefix(m, "router:") {
		return false
	}
	if strings.HasPrefix(m, TierPrefix) {
		return tierSlugRe.MatchString(strings.TrimPrefix(m, TierPrefix))
	}
	return true
}

// validateTargetSelectors enforces F17 §7/§8.1: a resolved target may only
// carry a model / reasoningLevel when the final engine has a verified selector
// for it (mirrors supportsModel/supportsEffort in engine_matrix.mjs). Any
// other combination is E0524 rather than a silently dropped parameter.
func validateTargetSelectors(engine, model, reasoning string) error {
	switch engine {
	case EngineClaude, EngineCodex, EngineAgy:
		// Verified model + effort selectors (agy 1.3.3 supports --model/--effort).
		return nil
	case EngineDeepSeek:
		// Model goes in the API request body (R12); no effort selector.
		if strings.TrimSpace(reasoning) != "" {
			return runtimeErrorf(ErrRouterTargetInvalid,
				"engine %q has no verified reasoning-effort selector; refusing reasoningLevel %q", engine, reasoning)
		}
		return nil
	default:
		if strings.TrimSpace(model) != "" {
			return runtimeErrorf(ErrRouterTargetInvalid,
				"engine %q has no verified model selector; refusing model %q", engine, model)
		}
		if strings.TrimSpace(reasoning) != "" {
			return runtimeErrorf(ErrRouterTargetInvalid,
				"engine %q has no verified reasoning-effort selector; refusing reasoningLevel %q", engine, reasoning)
		}
		return nil
	}
}

// checkRouterTopLevel verifies the router file has exactly one top-level key,
// x-aegis. F15 already enforces this at validate/apply time; doing it again
// keeps runtime resolution fail-closed on raw snapshots.
func checkRouterTopLevel(tree *definition.Tree, rt definition.RouterFile) error {
	for _, f := range tree.Files {
		if f.Path != rt.Path {
			continue
		}
		var top map[string]any
		if err := yaml.Unmarshal([]byte(f.Content), &top); err != nil {
			return runtimeErrorf(ErrRouterRuleInvalid, "router %q: invalid YAML: %v", rt.Slug, err)
		}
		if len(top) != 1 {
			return runtimeErrorf(errExtensionShape, "router %q: top-level may only contain 'x-aegis'", rt.Slug)
		}
		if _, ok := top["x-aegis"].(map[string]any); !ok {
			return runtimeErrorf(errExtensionShape, "router %q: top-level 'x-aegis' must be the only key and an object", rt.Slug)
		}
		return nil
	}
	return nil
}

// parseRouterConfig validates the x-aegis block of a router file:
// E0526 for invalid shape/type/rules, E0524 for non-concrete or missing
// targets and unknown engines (§7, §11, W15).
func parseRouterConfig(slug string, xa map[string]any) (*routerConfig, error) {
	rc := &routerConfig{
		spec:       RouterSpec{Slug: slug},
		routingMap: map[string]string{},
	}
	if xa == nil {
		return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: missing top-level x-aegis block", slug)
	}

	if v, exists := xa["name"]; exists {
		s, ok := v.(string)
		if !ok {
			return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: name must be a string", slug)
		}
		rc.spec.Name = s
	}

	typ, ok := xa["type"].(string)
	if !ok || (typ != "prompt" && typ != "complexity") {
		return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: type must be 'prompt' or 'complexity'", slug)
	}
	rc.spec.Type = typ

	def, ok := xa["default"].(string)
	if !ok || strings.TrimSpace(def) == "" {
		return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: default model is required", slug)
	}
	if !isConcreteTarget(def) {
		return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: default model %q must be concrete (not router:/auto)", slug, def)
	}
	rc.spec.Default = strings.TrimSpace(def)

	if v, exists := xa["engine"]; exists {
		s, ok := v.(string)
		if !ok || !ValidEngine(s) {
			return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: unknown engine %v", slug, v)
		}
		rc.spec.Engine = s
	}
	if v, exists := xa["reasoningLevel"]; exists {
		s, ok := v.(string)
		if !ok || !validReasoningLevel(s) {
			return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: reasoningLevel must be low, medium or high", slug)
		}
		rc.spec.ReasoningLevel = s
	}

	if v, exists := xa["routing"]; exists {
		switch typ {
		case "prompt":
			arr, ok := v.([]any)
			if !ok {
				return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: prompt routing must be an array of {description, model}", slug)
			}
			for i, item := range arr {
				m, ok := item.(map[string]any)
				if !ok {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: routing[%d] must be an object", slug, i)
				}
				desc, ok := m["description"].(string)
				if !ok || strings.TrimSpace(desc) == "" {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: routing[%d] requires a non-empty description", slug, i)
				}
				mod, ok := m["model"].(string)
				if !ok || strings.TrimSpace(mod) == "" {
					return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: routing[%d] requires a non-empty model", slug, i)
				}
				if !isConcreteTarget(mod) {
					return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: routing[%d] model %q must be concrete", slug, i, mod)
				}
				rc.routingList = append(rc.routingList, m)
				rc.spec.Routing = append(rc.spec.Routing, m)
			}
		case "complexity":
			m, ok := v.(map[string]any)
			if !ok {
				return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: complexity routing must be an object with easy/medium/hard keys", slug)
			}
			for k, val := range m {
				switch k {
				case "easy", "medium", "hard":
				default:
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: invalid complexity routing key %q", slug, k)
				}
				mod, ok := val.(string)
				if !ok || strings.TrimSpace(mod) == "" {
					return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: complexity routing %q requires a non-empty model", slug, k)
				}
				if !isConcreteTarget(mod) {
					return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: complexity routing %q model %q must be concrete", slug, k, mod)
				}
				rc.routingMap[k] = strings.TrimSpace(mod)
			}
		}
	}

	if v, exists := xa["rules"]; exists {
		arr, ok := v.([]any)
		if !ok {
			return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rules must be an array", slug)
		}
		rules := make([]RouterRule, 0, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] must be an object", slug, i)
			}
			for k := range m {
				switch k {
				case "when", "engine", "model", "reasoningLevel", "tier":
				default:
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] has unknown key %q", slug, i, k)
				}
			}
			var rule RouterRule
			whenRaw, exists := m["when"]
			if !exists {
				return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] requires a non-empty when map", slug, i)
			}
			wm, ok := whenRaw.(map[string]any)
			if !ok || len(wm) == 0 {
				return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] when must be a non-empty object", slug, i)
			}
			for wk, wv := range wm {
				switch wk {
				case "taskClass", "stage", "model", "workerRole", "complexity":
				default:
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] has unknown when key %q", slug, i, wk)
				}
				if !validWhenValue(wv) {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] when.%s must be a string or string array", slug, i, wk)
				}
			}
			rule.When = wm

			mod, ok := m["model"].(string)
			if !ok || strings.TrimSpace(mod) == "" {
				return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: rule[%d] requires a non-empty model", slug, i)
			}
			if !isConcreteTarget(mod) {
				return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: rule[%d] model %q must be concrete (not router:/auto)", slug, i, mod)
			}
			rule.Model = strings.TrimSpace(mod)

			if ev, exists := m["engine"]; exists {
				s, ok := ev.(string)
				if !ok || !ValidEngine(s) {
					return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: rule[%d] unknown engine %v", slug, i, ev)
				}
				rule.Engine = s
			}
			if rv, exists := m["reasoningLevel"]; exists {
				s, ok := rv.(string)
				if !ok || !validReasoningLevel(s) {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] reasoningLevel must be low, medium or high", slug, i)
				}
				rule.ReasoningLevel = s
			}
			if tv, exists := m["tier"]; exists {
				s, ok := tv.(string)
				if !ok {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] tier must be 'local' or 'cloud'", slug, i)
				}
				s = strings.ToLower(strings.TrimSpace(s))
				if s != "local" && s != "cloud" {
					return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: rule[%d] tier %q must be 'local' or 'cloud'", slug, i, s)
				}
				rule.Tier = s
			}
			rules = append(rules, rule)
		}
		rc.spec.Rules = rules
	}
	return rc, nil
}

func validWhenValue(v any) bool {
	switch t := v.(type) {
	case string:
		return true
	case []any:
		for _, item := range t {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	case []string:
		return true
	default:
		return false
	}
}

func whenValueMatches(want any, have string) bool {
	switch t := want.(type) {
	case string:
		return t != "" && t == have
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && s != "" && s == have {
				return true
			}
		}
		return false
	case []string:
		for _, s := range t {
			if s != "" && s == have {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// routerRuleMatches implements first-match matching: every key present in
// when must match the corresponding RouterInput field (string exact, list
// any-of). An empty when never matches.
func routerRuleMatches(when map[string]any, in RouterInput, requestedModel string) bool {
	if len(when) == 0 {
		return false
	}
	for key, want := range when {
		var have string
		switch key {
		case "stage":
			have = in.Stage
		case "taskClass":
			have = in.TaskClass
		case "complexity":
			have = in.Complexity
		case "workerRole":
			have = in.WorkerRole
		case "model":
			have = requestedModel
		default:
			return false
		}
		if !whenValueMatches(want, have) {
			return false
		}
	}
	return true
}

// resolveRouter loads routers/<slug>.yaml from the pinned snapshot and picks
// the target deterministically (§7): first matching rule, then the
// complexity/prompt fallback, with no LLM classifier and no silent chaining.
// A sovereign workspace rejects any target whose tier is "cloud" (W15).
func resolveRouter(snap definition.Snapshot, in RouterInput) (*RouterDecision, error) {
	tree, err := parseSnapshotTree(snap)
	if err != nil {
		return nil, err
	}
	slug := strings.TrimSpace(in.RouterSlug)
	slug = strings.TrimPrefix(slug, "router:")
	if slug == "" || strings.Contains(slug, "/") {
		return nil, runtimeErrorf(errRefRouterMissing, "router %q is missing or uses an unsupported shared alias", in.RouterSlug)
	}
	rt, ok := tree.Routers[slug]
	if !ok {
		return nil, runtimeErrorf(errRefRouterMissing, "router %q not found in definition snapshot", slug)
	}
	if rt.XAegis == nil {
		return nil, runtimeErrorf(ErrRouterRuleInvalid, "router %q: file must contain top-level x-aegis", slug)
	}
	if err := checkRouterTopLevel(tree, rt); err != nil {
		return nil, err
	}
	rc, err := parseRouterConfig(slug, rt.XAegis)
	if err != nil {
		return nil, err
	}

	tiers, err := EffectiveModelTiers(in.Tiers)
	if err != nil {
		return nil, err
	}
	baseEngine := strings.TrimSpace(in.BaseEngine)
	if baseEngine != "" && !ValidEngine(baseEngine) {
		return nil, runtimeErrorf(ErrRouterTargetInvalid, "router %q: unknown base engine %q", slug, baseEngine)
	}
	fallbackEngine := func() string {
		if baseEngine != "" {
			return baseEngine
		}
		return DefaultEngine
	}
	// resolveTargetFinal turns a rule/default model (possibly "tier:<slug>")
	// into a concrete {engine, model, tierKind} with W16 precedence:
	// explicit rule engine > tier engine > router engine > worker/base engine.
	resolveTargetFinal := func(modelExpr, explicitEngine, routerEngine, reasoning string) (string, string, map[string]any, error) {
		if IsTierModel(modelExpr) {
			tres, terr := resolveTierExpression(modelExpr, explicitEngine, routerEngine, tiers, in.Sovereign)
			if terr != nil {
				return "", "", nil, terr
			}
			if err := validateTargetSelectors(tres.Engine, tres.Model, reasoning); err != nil {
				return "", "", nil, err
			}
			fields := tierDecisionFields(tres)
			fields["reasoningLevel"] = reasoning
			return tres.Engine, tres.Model, fields, nil
		}
		engine := explicitEngine
		if engine == "" {
			engine = routerEngine
		}
		if engine == "" {
			engine = fallbackEngine()
		}
		if err := validateTargetSelectors(engine, modelExpr, reasoning); err != nil {
			return "", "", nil, err
		}
		return engine, modelExpr, map[string]any{
			"engine":         engine,
			"model":          modelExpr,
			"reasoningLevel": reasoning,
			"tier":           "",
		}, nil
	}

	requested := map[string]any{
		"engine": baseEngine,
		"model":  in.RequestedModel,
	}

	for i := range rc.spec.Rules {
		rule := rc.spec.Rules[i]
		if !routerRuleMatches(rule.When, in, in.RequestedModel) {
			continue
		}
		if in.Sovereign && strings.EqualFold(rule.Tier, "cloud") {
			return nil, runtimeErrorf(ErrSovereignCloudRouteDenied,
				"router %q rule %d targets tier=cloud, which a sovereign workspace forbids", slug, i)
		}
		reasoning := rule.ReasoningLevel
		if reasoning == "" {
			reasoning = rc.spec.ReasoningLevel
		}
		_, _, resolved, err := resolveTargetFinal(rule.Model, rule.Engine, rc.spec.Engine, reasoning)
		if err != nil {
			return nil, err
		}
		// W15 tier declared on the rule and W16 tierKind must agree in effect:
		// a rule declaring tier=cloud on a sovereign workspace was denied above.
		if resolved["tier"] == "" && rule.Tier != "" {
			resolved["tier"] = rule.Tier
		}
		matched := make(map[string]any, len(rule.When))
		for k, v := range rule.When {
			matched[k] = v
		}
		if IsTierModel(rule.Model) {
			requested["model_expr"] = rule.Model
		}
		return &RouterDecision{
			Router:    slug,
			Via:       "rule",
			RuleIndex: i,
			Matched:   matched,
			Requested: requested,
			Resolved:  resolved,
		}, nil
	}

	reasoning := rc.spec.ReasoningLevel
	var via, model string
	switch rc.spec.Type {
	case "complexity":
		via = "complexity"
		level := strings.ToLower(strings.TrimSpace(in.Complexity))
		switch level {
		case "easy", "hard":
			model = rc.routingMap[level]
			if model == "" {
				model = rc.routingMap["medium"]
			}
		case "medium":
			model = rc.routingMap["medium"]
		}
		if model == "" {
			model = rc.spec.Default
		}
	default: // "prompt": deterministic default, LLM classifier deferred to F18
		via = "default"
		model = rc.spec.Default
	}
	_, _, resolved, err := resolveTargetFinal(model, "", rc.spec.Engine, reasoning)
	if err != nil {
		return nil, err
	}
	if IsTierModel(model) {
		requested["model_expr"] = model
	}
	return &RouterDecision{
		Router:    slug,
		Via:       via,
		Requested: requested,
		Resolved:  resolved,
	}, nil
}
