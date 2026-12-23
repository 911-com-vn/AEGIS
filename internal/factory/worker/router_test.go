package worker

import (
	"reflect"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func routerSnap(routerYAML string) definition.Snapshot {
	return testSnap(map[string]string{
		"factory.yaml":         "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\nx-aegis: {}\n",
		"routers/by-task.yaml": routerYAML,
	})
}

const mainRouterYAML = `x-aegis:
  name: By task
  type: prompt
  default: claude-sonnet-4-6
  engine: claude
  routing:
    - { description: "Routine documentation changes", model: claude-haiku-4-5 }
    - { description: "Complex implementation or debugging", model: claude-opus-4-6 }
  rules:
    - when: { taskClass: docs, complexity: easy }
      engine: deepseek
      model: local-slm-14b
      tier: local
    - when: { taskClass: docs, stage: implement }
      engine: claude
      model: claude-haiku-4-5
      reasoningLevel: medium
      tier: cloud
    - when: { stage: [review, verify] }
      engine: codex
      model: gpt-5.3-codex
      reasoningLevel: high
      tier: cloud
    - when: { model: claude-opus-4-6, workerRole: implement }
      engine: claude
      model: claude-sonnet-4-6
      reasoningLevel: medium
      tier: cloud
`

func resolvedField(t *testing.T, d *RouterDecision, key string) string {
	t.Helper()
	if d == nil || d.Resolved == nil {
		t.Fatalf("nil decision/resolved")
	}
	v, ok := d.Resolved[key]
	if !ok {
		t.Fatalf("resolved missing key %q: %#v", key, d.Resolved)
	}
	s, _ := v.(string)
	return s
}

func TestRouterFirstMatchAndWhenKeys(t *testing.T) {
	snap := routerSnap(mainRouterYAML)

	cases := []struct {
		name      string
		in        RouterInput
		via       string
		ruleIndex int
		engine    string
		model     string
		reasoning string
		tier      string
	}{
		{
			name: "first-match-wins-over-later-matching-rule",
			in:   RouterInput{RouterSlug: "by-task", Stage: "implement", TaskClass: "docs", Complexity: "easy", WorkerRole: "implement", BaseEngine: "claude"},
			via:  "rule", ruleIndex: 0, engine: "deepseek", model: "local-slm-14b", reasoning: "", tier: "local",
		},
		{
			name: "all-when-keys-required-stage-and-taskClass",
			in:   RouterInput{RouterSlug: "by-task", Stage: "implement", TaskClass: "docs", Complexity: "hard", BaseEngine: "claude"},
			via:  "rule", ruleIndex: 1, engine: "claude", model: "claude-haiku-4-5", reasoning: "medium", tier: "cloud",
		},
		{
			name: "list-any-of-review",
			in:   RouterInput{RouterSlug: "by-task", Stage: "review", TaskClass: "other", BaseEngine: "claude"},
			via:  "rule", ruleIndex: 2, engine: "codex", model: "gpt-5.3-codex", reasoning: "high", tier: "cloud",
		},
		{
			name: "list-any-of-verify",
			in:   RouterInput{RouterSlug: "by-task", Stage: "verify", TaskClass: "other", BaseEngine: "claude"},
			via:  "rule", ruleIndex: 2, engine: "codex", model: "gpt-5.3-codex", reasoning: "high", tier: "cloud",
		},
		{
			name: "model-and-workerRole",
			in:   RouterInput{RouterSlug: "by-task", Stage: "other", RequestedModel: "claude-opus-4-6", WorkerRole: "implement", BaseEngine: "claude"},
			via:  "rule", ruleIndex: 3, engine: "claude", model: "claude-sonnet-4-6", reasoning: "medium", tier: "cloud",
		},
		{
			name: "prompt-default-no-requested-model",
			in:   RouterInput{RouterSlug: "by-task", Stage: "other", RequestedModel: "", WorkerRole: "implement", BaseEngine: "claude"},
			via:  "default", ruleIndex: 0, engine: "claude", model: "claude-sonnet-4-6", reasoning: "", tier: "",
		},
		{
			name: "prompt-default-missing-workerRole",
			in:   RouterInput{RouterSlug: "by-task", Stage: "other", RequestedModel: "claude-opus-4-6", WorkerRole: "review", BaseEngine: "claude"},
			via:  "default", ruleIndex: 0, engine: "claude", model: "claude-sonnet-4-6", reasoning: "", tier: "",
		},
		{
			name: "all-keys-must-match-not-any",
			in:   RouterInput{RouterSlug: "by-task", Stage: "other", TaskClass: "docs", Complexity: "hard", BaseEngine: "claude"},
			via:  "default", ruleIndex: 0, engine: "claude", model: "claude-sonnet-4-6", reasoning: "", tier: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := ResolveRouter(snap, tc.in)
			if err != nil {
				t.Fatalf("ResolveRouter: %v", err)
			}
			if d.Router != "by-task" || d.Via != tc.via || d.RuleIndex != tc.ruleIndex {
				t.Errorf("decision header = router %q via %q ruleIndex %d, want by-task/%s/%d", d.Router, d.Via, d.RuleIndex, tc.via, tc.ruleIndex)
			}
			if got := resolvedField(t, d, "engine"); got != tc.engine {
				t.Errorf("resolved.engine = %q, want %q", got, tc.engine)
			}
			if got := resolvedField(t, d, "model"); got != tc.model {
				t.Errorf("resolved.model = %q, want %q", got, tc.model)
			}
			if got := resolvedField(t, d, "reasoningLevel"); got != tc.reasoning {
				t.Errorf("resolved.reasoningLevel = %q, want %q", got, tc.reasoning)
			}
			if got := resolvedField(t, d, "tier"); got != tc.tier {
				t.Errorf("resolved.tier = %q, want %q", got, tc.tier)
			}
		})
	}

	// Evidence fields: requested + matched for a rule hit.
	d, err := ResolveRouter(snap, RouterInput{
		RouterSlug: "by-task", Stage: "implement", TaskClass: "docs", Complexity: "easy", BaseEngine: "codex", RequestedModel: "hint-model",
	})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if !reflect.DeepEqual(d.Requested, map[string]any{"engine": "codex", "model": "hint-model"}) {
		t.Errorf("requested = %#v", d.Requested)
	}
	wantMatched := map[string]any{"taskClass": "docs", "complexity": "easy"}
	if !reflect.DeepEqual(d.Matched, wantMatched) {
		t.Errorf("matched = %#v, want %#v", d.Matched, wantMatched)
	}

	// Default fallback: no matched map, requested still recorded.
	d, err = ResolveRouter(snap, RouterInput{RouterSlug: "by-task", Stage: "other", BaseEngine: "claude"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if d.Matched != nil || d.RuleIndex != 0 {
		t.Errorf("default decision matched/ruleIndex = %#v/%d, want nil/0", d.Matched, d.RuleIndex)
	}
	if !reflect.DeepEqual(d.Requested, map[string]any{"engine": "claude", "model": ""}) {
		t.Errorf("default requested = %#v", d.Requested)
	}
}

func TestRouterSovereignRejectsCloudTier(t *testing.T) {
	snap := routerSnap(mainRouterYAML)

	// Local tier rule is allowed on a sovereign workspace.
	d, err := ResolveRouter(snap, RouterInput{
		RouterSlug: "by-task", Stage: "implement", TaskClass: "docs", Complexity: "easy", BaseEngine: "claude", Sovereign: true,
	})
	if err != nil {
		t.Fatalf("sovereign local rule rejected: %v", err)
	}
	if resolvedField(t, d, "tier") != "local" {
		t.Errorf("tier = %q, want local", resolvedField(t, d, "tier"))
	}

	// Cloud tier rules are denied, even if a later rule would be local.
	cloudInputs := []RouterInput{
		{RouterSlug: "by-task", Stage: "implement", TaskClass: "docs", Complexity: "hard", BaseEngine: "claude", Sovereign: true},
		{RouterSlug: "by-task", Stage: "review", BaseEngine: "claude", Sovereign: true},
		{RouterSlug: "by-task", Stage: "other", RequestedModel: "claude-opus-4-6", WorkerRole: "implement", BaseEngine: "claude", Sovereign: true},
	}
	for _, in := range cloudInputs {
		_, err := ResolveRouter(snap, in)
		expectCode(t, err, ErrSovereignCloudRouteDenied)
	}

	// The same cloud rules are allowed where the workspace is not sovereign.
	if _, err := ResolveRouter(snap, RouterInput{RouterSlug: "by-task", Stage: "review", BaseEngine: "claude"}); err != nil {
		t.Fatalf("non-sovereign cloud rule rejected: %v", err)
	}

	firstCloudWins := routerSnap(`x-aegis:
  type: prompt
  default: fallback-model
  rules:
    - when: { stage: review }
      model: cloud-model
      tier: cloud
    - when: { stage: review }
      model: local-model
      tier: local
`)
	_, err = ResolveRouter(firstCloudWins, RouterInput{RouterSlug: "by-task", Stage: "review", Sovereign: true})
	expectCode(t, err, ErrSovereignCloudRouteDenied)

	// Prompt default fallback without tier is not cloud.
	d, err = ResolveRouter(snap, RouterInput{RouterSlug: "by-task", Stage: "other", BaseEngine: "claude", Sovereign: true})
	if err != nil {
		t.Fatalf("sovereign prompt default rejected: %v", err)
	}
	if resolvedField(t, d, "tier") != "" {
		t.Errorf("default tier = %q, want empty", resolvedField(t, d, "tier"))
	}
}

func TestRouterEngineAndReasoningFallbacks(t *testing.T) {
	// No router engine, no rule engine, no reasoningLevel anywhere.
	snap := routerSnap(`x-aegis:
  type: prompt
  default: fallback-model
  rules:
    - when: { stage: review }
      model: rule-model
`)
	d, err := ResolveRouter(snap, RouterInput{RouterSlug: "by-task", Stage: "review", BaseEngine: "codex"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if resolvedField(t, d, "engine") != "codex" || resolvedField(t, d, "model") != "rule-model" || resolvedField(t, d, "reasoningLevel") != "" {
		t.Errorf("unexpected rule fallbacks: %#v", d.Resolved)
	}
	if resolvedField(t, d, "tier") != "" {
		t.Errorf("tier should default to empty string, got %q", resolvedField(t, d, "tier"))
	}

	d, err = ResolveRouter(snap, RouterInput{RouterSlug: "by-task", Stage: "other", BaseEngine: ""})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if resolvedField(t, d, "engine") != DefaultEngine {
		t.Errorf("engine with empty base = %q, want %q", resolvedField(t, d, "engine"), DefaultEngine)
	}

	// Router engine and reasoningLevel apply to rule targets that omit them
	// and to the default fallback.
	routerSpec := routerSnap(`x-aegis:
  type: prompt
  default: default-model
  engine: claude
  reasoningLevel: high
  rules:
    - when: { stage: review }
      model: rule-model
      tier: cloud
`)
	d, err = ResolveRouter(routerSpec, RouterInput{RouterSlug: "by-task", Stage: "review", BaseEngine: "codex"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if resolvedField(t, d, "engine") != "claude" || resolvedField(t, d, "reasoningLevel") != "high" {
		t.Errorf("router-level engine/reasoning not applied: %#v", d.Resolved)
	}

	// Empty rules list behaves like no rule.
	emptyRules := routerSnap(`x-aegis:
  type: prompt
  default: default-model
  rules: []
`)
	d, err = ResolveRouter(emptyRules, RouterInput{RouterSlug: "by-task", Stage: "review"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if d.Via != "default" || resolvedField(t, d, "model") != "default-model" {
		t.Errorf("empty rules decision = %+v", d)
	}
}

func TestRouterComplexityFallback(t *testing.T) {
	full := routerSnap(`x-aegis:
  type: complexity
  default: fallback-model
  engine: claude
  routing:
    easy: easy-model
    medium: medium-model
    hard: hard-model
`)
	cases := []struct {
		complexity string
		model      string
	}{
		{"easy", "easy-model"},
		{"medium", "medium-model"},
		{"hard", "hard-model"},
		{"", "fallback-model"},
		{"unknown", "fallback-model"},
	}
	for _, tc := range cases {
		d, err := ResolveRouter(full, RouterInput{RouterSlug: "by-task", Complexity: tc.complexity, BaseEngine: "codex"})
		if err != nil {
			t.Fatalf("complexity %q: %v", tc.complexity, err)
		}
		if d.Via != "complexity" || resolvedField(t, d, "model") != tc.model {
			t.Errorf("complexity %q: via/model = %q/%q, want complexity/%q", tc.complexity, d.Via, resolvedField(t, d, "model"), tc.model)
		}
		if resolvedField(t, d, "tier") != "" {
			t.Errorf("complexity fallback tier = %q, want empty", resolvedField(t, d, "tier"))
		}
		if d.Matched != nil || d.RuleIndex != 0 {
			t.Errorf("complexity fallback matched/ruleIndex = %#v/%d", d.Matched, d.RuleIndex)
		}
	}

	noEasy := routerSnap(`x-aegis:
  type: complexity
  default: fallback-model
  routing:
    medium: medium-model
    hard: hard-model
`)
	d, err := ResolveRouter(noEasy, RouterInput{RouterSlug: "by-task", Complexity: "easy"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if resolvedField(t, d, "model") != "medium-model" || d.Via != "complexity" {
		t.Errorf("easy missing should fall back to medium model, got %#v", d.Resolved)
	}

	onlyEasy := routerSnap(`x-aegis:
  type: complexity
  default: fallback-model
  routing:
    easy: easy-model
`)
	for _, tc := range []struct{ in, want string }{
		{"hard", "fallback-model"}, {"medium", "fallback-model"}, {"", "fallback-model"}, {"easy", "easy-model"},
	} {
		d, err := ResolveRouter(onlyEasy, RouterInput{RouterSlug: "by-task", Complexity: tc.in})
		if err != nil {
			t.Fatalf("ResolveRouter: %v", err)
		}
		if resolvedField(t, d, "model") != tc.want {
			t.Errorf("only-easy complexity %q: model = %q, want %q", tc.in, resolvedField(t, d, "model"), tc.want)
		}
	}

	// Rules win over complexity routing when they match.
	both := routerSnap(`x-aegis:
  type: complexity
  default: fallback-model
  routing:
    easy: easy-model
  rules:
    - when: { taskClass: docs }
      model: rule-model
      tier: cloud
`)
	d, err = ResolveRouter(both, RouterInput{RouterSlug: "by-task", TaskClass: "docs", Complexity: "easy"})
	if err != nil {
		t.Fatalf("ResolveRouter: %v", err)
	}
	if d.Via != "rule" || resolvedField(t, d, "model") != "rule-model" {
		t.Errorf("matching rule should win over complexity routing: %+v", d)
	}
}

func TestRouterInvalidTargetsE0524(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		in   RouterInput
	}{
		{"default-auto", "x-aegis:\n  type: prompt\n  default: auto\n", RouterInput{Stage: "s"}},
		{"default-chained-router", "x-aegis:\n  type: prompt\n  default: router:other\n", RouterInput{Stage: "s"}},
		{"default-missing", "x-aegis:\n  type: prompt\n", RouterInput{Stage: "s"}},
		{"default-empty", "x-aegis:\n  type: prompt\n  default: \"   \"\n", RouterInput{Stage: "s"}},
		{"rule-model-auto", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: auto\n", RouterInput{Stage: "s"}},
		{"rule-model-router-prefix", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: router:next\n", RouterInput{Stage: "s"}},
		{"rule-model-missing", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: claude\n", RouterInput{Stage: "s"}},
		{"unused-rule-invalid-target-still-rejected", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: never }\n      model: auto\n", RouterInput{Stage: "s"}},
		{"rule-engine-unknown", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: bogus\n      model: m\n", RouterInput{Stage: "s"}},
		{"rule-engine-non-string", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: 7\n      model: m\n", RouterInput{Stage: "s"}},
		{"router-engine-unknown", "x-aegis:\n  type: prompt\n  default: d-model\n  engine: bogus\n", RouterInput{Stage: "s"}},
		{"prompt-routing-model-router", "x-aegis:\n  type: prompt\n  default: d-model\n  routing:\n    - { description: desc, model: router:next }\n", RouterInput{Stage: "s"}},
		{"prompt-routing-model-missing", "x-aegis:\n  type: prompt\n  default: d-model\n  routing:\n    - { description: desc }\n", RouterInput{Stage: "s"}},
		{"complexity-routing-auto", "x-aegis:\n  type: complexity\n  default: d-model\n  routing: { easy: auto }\n", RouterInput{Stage: "s"}},
		{"complexity-routing-non-string", "x-aegis:\n  type: complexity\n  default: d-model\n  routing: { easy: 12 }\n", RouterInput{Stage: "s"}},
		{"base-engine-unknown", "x-aegis:\n  type: prompt\n  default: d-model\n", RouterInput{Stage: "s", BaseEngine: "bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.RouterSlug = "by-task"
			_, err := ResolveRouter(routerSnap(tc.yaml), tc.in)
			expectCode(t, err, ErrRouterTargetInvalid)
		})
	}
}

func TestRouterInvalidRulesE0526(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"type-invalid", "x-aegis:\n  type: hybrid\n  default: d-model\n"},
		{"type-missing", "x-aegis:\n  default: d-model\n"},
		{"rules-not-list", "x-aegis:\n  type: prompt\n  default: d-model\n  rules: { when: { stage: s } }\n"},
		{"rule-not-object", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - just-a-string\n"},
		{"rule-missing-when", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - model: m\n"},
		{"rule-empty-when", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: {}\n      model: m\n"},
		{"rule-when-not-object", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: [stage]\n      model: m\n"},
		{"rule-when-unknown-key", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { priority: high }\n      model: m\n"},
		{"rule-when-value-int", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: 3 }\n      model: m\n"},
		{"rule-when-list-non-string", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: [review, 3] }\n      model: m\n"},
		{"rule-unknown-key", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: m\n      priority: 1\n"},
		{"rule-tier-invalid", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: m\n      tier: edge\n"},
		{"rule-tier-non-string", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: m\n      tier: 1\n"},
		{"rule-reasoning-invalid", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      model: m\n      reasoningLevel: extreme\n"},
		{"router-reasoning-invalid", "x-aegis:\n  type: prompt\n  default: d-model\n  reasoningLevel: extreme\n"},
		{"prompt-routing-wrong-type", "x-aegis:\n  type: prompt\n  default: d-model\n  routing: not-a-list\n"},
		{"complexity-routing-wrong-type", "x-aegis:\n  type: complexity\n  default: d-model\n  routing: [easy, medium]\n"},
		{"prompt-routing-entry-not-object", "x-aegis:\n  type: prompt\n  default: d-model\n  routing:\n    - just-a-string\n"},
		{"prompt-routing-missing-description", "x-aegis:\n  type: prompt\n  default: d-model\n  routing:\n    - { model: m }\n"},
		{"complexity-routing-unknown-key", "x-aegis:\n  type: complexity\n  default: d-model\n  routing: { extreme: m }\n"},
		{"name-non-string", "x-aegis:\n  name: 5\n  type: prompt\n  default: d-model\n"},
		{"missing-x-aegis", "type: prompt\ndefault: d-model\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolveRouter(routerSnap(tc.yaml), RouterInput{RouterSlug: "by-task", Stage: "s"})
			expectCode(t, err, ErrRouterRuleInvalid)
		})
	}

	// Extra top-level keys are refused by the F15 shape rule (E0304).
	extra := routerSnap("name: top-level\nx-aegis:\n  type: prompt\n  default: d-model\n")
	_, err := ResolveRouter(extra, RouterInput{RouterSlug: "by-task", Stage: "s"})
	expectCode(t, err, errExtensionShape)
}

func TestRouterSelectorCapabilityE0524(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"rule-engine-mock-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: mock\n      model: m\n"},
		{"rule-engine-agy-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: agy\n      model: m\n"},
		{"rule-engine-acp-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: acp\n      model: m\n"},
		{"rule-engine-qodercli-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: qodercli\n      model: m\n"},
		{"default-engine-mock-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n  engine: mock\n"},
		{"deepseek-effort-unsupported-in-rule", "x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: deepseek\n      model: m\n      reasoningLevel: high\n"},
		{"deepseek-effort-unsupported-router-level", "x-aegis:\n  type: prompt\n  default: d-model\n  engine: deepseek\n  reasoningLevel: low\n"},
		{"base-engine-agy-fallback-with-model", "x-aegis:\n  type: prompt\n  default: d-model\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := RouterInput{RouterSlug: "by-task", Stage: "s", BaseEngine: "claude"}
			if tc.name == "base-engine-agy-fallback-with-model" {
				in.BaseEngine = "agy"
			}
			_, err := ResolveRouter(routerSnap(tc.yaml), in)
			expectCode(t, err, ErrRouterTargetInvalid)
		})
	}

	// deepseek supports model (API body) without reasoning effort; claude and
	// codex support both; rule-level engine without model is already rejected
	// as E0524 above, and reasoningLevel alone on deepseek is refused.
	okDeepSeek := routerSnap("x-aegis:\n  type: prompt\n  default: deepseek-chat\n  engine: deepseek\n")
	d, err := ResolveRouter(okDeepSeek, RouterInput{RouterSlug: "by-task", Stage: "s", BaseEngine: "claude"})
	if err != nil {
		t.Fatalf("deepseek model-only target rejected: %v", err)
	}
	if resolvedField(t, d, "engine") != "deepseek" || resolvedField(t, d, "model") != "deepseek-chat" {
		t.Errorf("unexpected deepseek decision: %#v", d.Resolved)
	}

	// Error ordering: a sovereign cloud rule is denied before selector checks.
	sovereignCloud := routerSnap("x-aegis:\n  type: prompt\n  default: d-model\n  rules:\n    - when: { stage: s }\n      engine: mock\n      model: m\n      tier: cloud\n")
	_, err = ResolveRouter(sovereignCloud, RouterInput{RouterSlug: "by-task", Stage: "s", Sovereign: true})
	expectCode(t, err, ErrSovereignCloudRouteDenied)
}

func TestRouterLookupErrorsE0409(t *testing.T) {
	snap := routerSnap(mainRouterYAML)
	cases := []RouterInput{
		{RouterSlug: "missing", Stage: "s"},
		{RouterSlug: "", Stage: "s"},
		{RouterSlug: "shared/by-task", Stage: "s"},
	}
	for _, in := range cases {
		_, err := ResolveRouter(snap, in)
		expectCode(t, err, errRefRouterMissing)
	}

	// Routers are gated when factory.yaml has no x-aegis block (F15 W0303).
	gated := testSnap(map[string]string{
		"factory.yaml":         "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\n",
		"routers/by-task.yaml": mainRouterYAML,
	})
	_, err := ResolveRouter(gated, RouterInput{RouterSlug: "by-task", Stage: "s"})
	expectCode(t, err, errRefRouterMissing)

	// A "router:" prefix is tolerated on the slug input.
	d, err := ResolveRouter(snap, RouterInput{RouterSlug: "router:by-task", Stage: "review", BaseEngine: "claude"})
	if err != nil {
		t.Fatalf("ResolveRouter with router: prefix: %v", err)
	}
	if d.Router != "by-task" || d.Via != "rule" {
		t.Errorf("unexpected decision: %+v", d)
	}
}
