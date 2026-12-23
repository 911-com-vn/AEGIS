package worker

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

// W16 Semantic Model Tiers: definitions pin a stable alias ("tier:mini") and
// Gateway maps it centrally via AEGIS_MODEL_TIERS:
//
//	{"mini":{"model":"claude-haiku-4-5","tierKind":"cloud"},
//	 "local-fast":{"engine":"deepseek","model":"local-slm-14b","tierKind":"local"}}
//
// Retiring or upgrading a provider model then requires one env edit instead of
// rewriting every worker.md / scorer.md.
const (
	TierPrefix   = "tier:"
	TierKind     = "tierKind"
	TierLocal    = "local"
	TierCloud    = "cloud"
	ModelTierEnv = "AEGIS_MODEL_TIERS"
)

var tierSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ModelTier is one entry of AEGIS_MODEL_TIERS. Engine is optional; when set it
// overrides the fallback/router engine for that concrete target.
type ModelTier struct {
	Engine   string `json:"engine,omitempty"`
	Model    string `json:"model"`
	TierKind string `json:"tierKind"`
}

// ModelTierRegistry is the validated runtime form of AEGIS_MODEL_TIERS.
type ModelTierRegistry struct {
	Tiers map[string]ModelTier
}

// LoadModelTiersFromEnv parses and validates the AEGIS_MODEL_TIERS JSON blob.
// An empty string means no tier registry is configured (nil, nil). Malformed
// JSON or invalid entries fail closed rather than silently passing through the
// "tier:<slug>" expression.
func LoadModelTiersFromEnv(raw string) (*ModelTierRegistry, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var tiers map[string]ModelTier
	if err := json.Unmarshal([]byte(raw), &tiers); err != nil {
		return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s invalid JSON: %v", ModelTierEnv, err)
	}
	if len(tiers) == 0 {
		return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s has no tiers", ModelTierEnv)
	}
	for slug, t := range tiers {
		if !tierSlugRe.MatchString(slug) {
			return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s: invalid tier slug %q", ModelTierEnv, slug)
		}
		if strings.TrimSpace(t.Model) == "" || !isConcreteTarget(t.Model) {
			return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s: tier %q requires a concrete model", ModelTierEnv, slug)
		}
		if t.TierKind != TierLocal && t.TierKind != TierCloud {
			return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s: tier %q tierKind must be %q or %q", ModelTierEnv, slug, TierLocal, TierCloud)
		}
		if t.Engine != "" && !ValidEngine(t.Engine) {
			return nil, runtimeErrorf(ErrRouterTargetInvalid, "%s: tier %q has unknown engine %q", ModelTierEnv, slug, t.Engine)
		}
	}
	return &ModelTierRegistry{Tiers: tiers}, nil
}

// EffectiveModelTiers returns reg if supplied, else loads AEGIS_MODEL_TIERS from
// the process environment. Gateway wiring therefore needs no code change to
// activate semantic tiers.
func EffectiveModelTiers(reg *ModelTierRegistry) (*ModelTierRegistry, error) {
	if reg != nil {
		return reg, nil
	}
	return LoadModelTiersFromEnv(os.Getenv(ModelTierEnv))
}

// IsTierModel reports whether a model expression is a W16 semantic tier alias.
func IsTierModel(model string) bool {
	return strings.HasPrefix(strings.TrimSpace(model), TierPrefix)
}

// tierResult is the concrete target resolved from a tier:<slug> expression.
type tierResult struct {
	Slug     string
	Tier     ModelTier
	Engine   string // effective engine after tier precedence
	Model    string
	TierKind string
}

// resolveTierExpression resolves "tier:<slug>" against the registry and applies
// the sovereign cloud-route guard. explicitEngine wins over tier.Engine (rule
// declaration > centralized tier > router/worker default); otherwise tier.Engine
// wins over the fallback engine.
func resolveTierExpression(expr, explicitEngine, fallbackEngine string, reg *ModelTierRegistry, sovereign bool) (tierResult, error) {
	slug := strings.TrimPrefix(strings.TrimSpace(expr), TierPrefix)
	if !tierSlugRe.MatchString(slug) {
		return tierResult{}, runtimeErrorf(ErrRouterTargetInvalid, "invalid semantic tier alias %q", expr)
	}
	if reg == nil || reg.Tiers == nil {
		return tierResult{}, runtimeErrorf(ErrRouterTargetInvalid, "semantic tier %q not found (%s not configured)", slug, ModelTierEnv)
	}
	t, ok := reg.Tiers[slug]
	if !ok {
		return tierResult{}, runtimeErrorf(ErrRouterTargetInvalid, "semantic tier %q not found", slug)
	}
	if sovereign && t.TierKind == TierCloud {
		return tierResult{}, runtimeErrorf(ErrSovereignCloudRouteDenied,
			"semantic tier %q has tierKind=cloud, which a sovereign workspace forbids", slug)
	}
	engine := explicitEngine
	if engine == "" {
		engine = t.Engine
	}
	if engine == "" {
		engine = fallbackEngine
	}
	if engine == "" {
		engine = DefaultEngine
	}
	if !ValidEngine(engine) {
		return tierResult{}, runtimeErrorf(ErrRouterTargetInvalid, "semantic tier %q resolves to unknown engine %q", slug, engine)
	}
	return tierResult{
		Slug: slug, Tier: t, Engine: engine,
		Model: strings.TrimSpace(t.Model), TierKind: t.TierKind,
	}, nil
}

// tierDecisionFields writes the effective tier into router_decision.resolved.
func tierDecisionFields(res tierResult) map[string]any {
	return map[string]any{
		"engine":         res.Engine,
		"model":          res.Model,
		"reasoningLevel": "",
		"tier":           res.TierKind,
		"tier_kind":      res.TierKind,
		"tier_slug":      res.Slug,
		"tier_model":     res.Model,
		"tier_engine":    res.Tier.Engine,
	}
}
