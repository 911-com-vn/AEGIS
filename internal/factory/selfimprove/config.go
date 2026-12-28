// Package selfimprove implements F20 self-improvement: opt-in failure
// aggregation, follow-up runs via queue.Enqueue, regression-gated candidate
// evaluation (F20-D9), full-harness classification (F20-D10), PR / approval
// proposals and reviewer decision routing.
//
// Load-bearing rule R27: no code path in this package calls F15
// definitions/apply|sync or GitHub merge. Human review remains the final gate.
package selfimprove

import (
	"fmt"
	"math"
	"net/mail"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
	"gopkg.in/yaml.v3"
)

const (
	DefaultFailedRunThreshold = 25
	MinFailedRunThreshold     = 1
	MaxFailedRunThreshold     = 50
	FailureAgeDays            = 7
	MaxClaimedFailures        = 50
	DefaultApprovalTTLHours   = 336 // 14 days
	MaxDiffPatchBytes         = 256 << 10

	ModeDefinitionPR  = "definition_pr"
	ModeConsole       = "console_proposal"
	ReviewerAdmins    = "admins"
	ReviewerTeam      = "team"
	ReviewerCustom    = "custom"
	ReviewerNone      = "none"
	TaskWorkerKey     = "_task"
	ActionImprovement = "factory.improvement"
	EvidenceSchemaV1  = "aegis.improvement_result.v1"
	ContextKind       = "self_improvement"
)

// HarnessComponent is one of the five full-harness surfaces an improvement may
// change (F20-D10).
type HarnessComponent string

const (
	ComponentPrompt     HarnessComponent = "prompt"
	ComponentSkill      HarnessComponent = "skill"
	ComponentRouter     HarnessComponent = "router"
	ComponentToolConfig HarnessComponent = "tool_config"
	ComponentAppCode    HarnessComponent = "app_code"
)

var validHarnessComponents = map[HarnessComponent]bool{
	ComponentPrompt: true, ComponentSkill: true, ComponentRouter: true,
	ComponentToolConfig: true, ComponentAppCode: true,
}

// RegressionGate configures F20-D9 candidate evaluation via the F18 Candidate
// Diff Benchmark. Fail-closed: when enabled, failing candidates never open a PR.
type RegressionGate struct {
	Enabled        bool    `json:"enabled"`
	SuiteSlug      string  `json:"suite_slug,omitempty"`
	MaxCandidates  int     `json:"max_candidates,omitempty"`
	MinScoreDelta  float64 `json:"min_score_delta,omitempty"`
	MaxRegressions int     `json:"max_regressions,omitempty"`
	EvalBudgetUSD  float64 `json:"eval_budget_usd,omitempty"`
}

// Config is the parsed x-aegis.selfImprovement extension block.
type Config struct {
	Enabled            bool           `json:"enabled"`
	Mode               string         `json:"mode"`
	FailedRunThreshold int            `json:"failed_run_threshold"`
	ReviewerType       string         `json:"reviewer_type"`
	ReviewerEmails     []string       `json:"reviewer_emails,omitempty"`
	BudgetUSD          float64        `json:"budget_usd,omitempty"`
	FactoryBudgetUSD   float64        `json:"factory_budget_usd,omitempty"`
	RegressionGate     RegressionGate `json:"regression_gate"`
	// Auto starts improvement runs without a person asking, within the daily limits.
	Auto bool `json:"auto,omitempty"`
}

// DefaultConfig returns the safe defaults of F20-D2.
func DefaultConfig() Config {
	return Config{
		Enabled:            false,
		Mode:               ModeConsole,
		FailedRunThreshold: DefaultFailedRunThreshold,
		ReviewerType:       ReviewerAdmins,
		ReviewerEmails:     []string{},
	}
}

// ParseConfig reads x-aegis.selfImprovement from a factory definition tree.
// Absence of the block leaves self-improvement disabled (F20-D2). Validation
// errors follow the §2.4 error-code table.
func ParseConfig(files []definition.File) (Config, []string) {
	cfg := DefaultConfig()
	var errs []string
	for _, f := range files {
		if f.Path != "factory.yaml" {
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(f.Content), &doc); err != nil {
			return cfg, []string{"self_improvement.config_unparseable"}
		}
		xa, _ := doc["x-aegis"].(map[string]any)
		raw, exists := xa["selfImprovement"]
		if !exists || raw == nil {
			return cfg, errs
		}
		m, ok := raw.(map[string]any)
		if !ok {
			return cfg, append(errs, "self_improvement.config_invalid")
		}
		cfg.Enabled = true
		if v, ok := m["mode"]; ok {
			s, ok := v.(string)
			if !ok || (s != ModeDefinitionPR && s != ModeConsole) {
				errs = append(errs, "self_improvement.mode_invalid")
			} else {
				cfg.Mode = s
			}
		}
		if v, ok := m["auto"]; ok {
			if cfg.Auto, ok = v.(bool); !ok {
				errs = append(errs, "self_improvement.auto_invalid")
			}
		}
		if v, ok := m["failedRunThreshold"]; ok {
			n, ok := numericInt(v)
			if !ok || n < MinFailedRunThreshold || n > MaxFailedRunThreshold {
				errs = append(errs, "self_improvement.threshold_out_of_range")
			} else {
				cfg.FailedRunThreshold = n
			}
		}
		if v, ok := m["reviewerType"]; ok {
			s, ok := v.(string)
			if !ok || !validReviewerType(s) {
				errs = append(errs, "self_improvement.reviewer_type_invalid")
			} else {
				cfg.ReviewerType = s
			}
		}
		if v, ok := m["reviewerEmails"]; ok {
			arr, ok := v.([]any)
			if cfg.ReviewerType != ReviewerCustom {
				if ok && len(arr) > 0 {
					errs = append(errs, "self_improvement.reviewer_emails_only_custom")
				}
			} else {
				if !ok || len(arr) == 0 {
					errs = append(errs, "self_improvement.reviewer_emails_only_custom")
				}
				for _, item := range arr {
					s, ok := item.(string)
					if !ok || !validEmail(s) {
						errs = append(errs, "self_improvement.reviewer_email_invalid")
						continue
					}
					cfg.ReviewerEmails = append(cfg.ReviewerEmails, s)
				}
			}
		}
		if v, ok := m["budgetUSD"]; ok {
			n, ok := numericFloat(v)
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1000 {
				errs = append(errs, "self_improvement.budget_usd_invalid")
			} else {
				cfg.BudgetUSD = n
			}
		}
		if b, ok := xa["budget"].(map[string]any); ok {
			if v, ok := b["maxUsdPerTask"]; ok {
				if n, ok := numericFloat(v); ok && n >= 0 && n <= 100000 {
					cfg.FactoryBudgetUSD = n
				}
			}
		}
		if v, ok := m["regressionGate"]; ok && v != nil {
			gm, ok := v.(map[string]any)
			if !ok {
				errs = append(errs, "self_improvement.regression_gate_invalid")
			} else {
				cfg.RegressionGate, errs = parseRegressionGate(gm, errs)
			}
		}
		return cfg, errs
	}
	return cfg, errs
}

func parseRegressionGate(m map[string]any, errs []string) (RegressionGate, []string) {
	g := RegressionGate{MaxCandidates: 1}
	if v, ok := m["enabled"]; ok {
		b, ok := v.(bool)
		if !ok {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		} else {
			g.Enabled = b
		}
	}
	if v, ok := m["suiteSlug"]; ok {
		s, ok := v.(string)
		if ok {
			g.SuiteSlug = strings.TrimSpace(s)
		}
	}
	if v, ok := m["maxCandidates"]; ok {
		n, ok := numericInt(v)
		if !ok || n < 1 || n > 3 {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		} else {
			g.MaxCandidates = n
		}
	}
	if v, ok := m["minScoreDelta"]; ok {
		n, ok := numericFloat(v)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < -1 || n > 1 {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		} else {
			g.MinScoreDelta = n
		}
	}
	if v, ok := m["maxRegressions"]; ok {
		n, ok := numericInt(v)
		if !ok || n < 0 {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		} else {
			g.MaxRegressions = n
		}
	}
	if v, ok := m["evalBudgetUSD"]; ok {
		n, ok := numericFloat(v)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1000 {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		} else {
			g.EvalBudgetUSD = n
		}
	}
	if g.Enabled && g.SuiteSlug == "" {
		errs = append(errs, "self_improvement.regression_gate_invalid")
	}
	return g, errs
}

// ValidateConfig performs the full §2.4 validation on an active definition
// snapshot plus factory provenance and benchmark suite existence.
func ValidateConfig(files []definition.File, factory definition.Factory, availableSuites []string) (Config, []string) {
	cfg, errs := ParseConfig(files)
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "scorers/") || !strings.HasSuffix(f.Path, "/scorer.md") {
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(f.Content), &doc); err != nil {
			continue
		}
		xa, _ := doc["x-aegis"].(map[string]any)
		if v, exists := xa["selfImprovement"]; exists {
			if _, ok := v.(bool); !ok {
				errs = append(errs, "self_improvement.scorer_optin_invalid")
			}
		}
	}
	if !cfg.Enabled {
		return cfg, errs
	}
	if cfg.Mode == ModeDefinitionPR && (factory.Source != "git" || factory.GitRepo == "") {
		errs = append(errs, "self_improvement.definition_pr_unavailable")
	}
	if cfg.RegressionGate.Enabled {
		found := false
		for _, s := range availableSuites {
			if s == cfg.RegressionGate.SuiteSlug {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, "self_improvement.regression_gate_invalid")
		}
	}
	return cfg, errs
}

// ScorerOptIn returns the set of scorer slugs with x-aegis.selfImprovement true.
func ScorerOptIn(files []definition.File) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "scorers/") || !strings.HasSuffix(f.Path, "/scorer.md") {
			continue
		}
		slug := strings.TrimSuffix(strings.TrimPrefix(f.Path, "scorers/"), "/scorer.md")
		if strings.Contains(slug, "/") {
			continue
		}
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(f.Content), &doc); err != nil {
			continue
		}
		xa, _ := doc["x-aegis"].(map[string]any)
		b, _ := xa["selfImprovement"].(bool)
		if b {
			out[slug] = true
		}
	}
	return out
}

// AgentGuidance reads optional self-improvement/agent.md frontmatter for engine
// / model / profile / runnerLabels, falling back to factory defaults when absent.
// Snapshot carries the pinned definition snapshot used by the F20-F1 security
// floor resolution (never trusted to lower the floor).
type AgentGuidance struct {
	Engine       string
	Model        string
	Profile      string
	RunnerLabels []string
	Body         string
	Snapshot     definition.Snapshot
}

func ParseAgentGuidance(files []definition.File) AgentGuidance {
	var g AgentGuidance
	for _, f := range files {
		if f.Path != "self-improvement/agent.md" {
			continue
		}
		content := strings.TrimSpace(f.Content)
		if strings.HasPrefix(content, "---") {
			parts := strings.SplitN(content, "---", 3)
			if len(parts) >= 3 {
				var doc map[string]any
				if err := yaml.Unmarshal([]byte(parts[1]), &doc); err == nil {
					if xa, ok := doc["x-aegis"].(map[string]any); ok {
						g.Engine, _ = xa["engine"].(string)
						g.Model, _ = xa["model"].(string)
						g.Profile, _ = xa["profile"].(string)
						if arr, ok := xa["runnerLabels"].([]any); ok {
							for _, v := range arr {
								if s, ok := v.(string); ok {
									g.RunnerLabels = append(g.RunnerLabels, s)
								}
							}
						}
					}
				}
				g.Body = strings.TrimSpace(parts[2])
			}
		} else {
			g.Body = content
		}
		return g
	}
	return g
}

func validReviewerType(s string) bool {
	return s == ReviewerAdmins || s == ReviewerTeam || s == ReviewerCustom || s == ReviewerNone
}

func validEmail(s string) bool {
	if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\r\n") {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s
}

var reIntString = regexp.MustCompile(`^-?\d+$`)

func numericInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if math.Trunc(n) != n {
			return 0, false
		}
		return int(n), true
	case string:
		if !reIntString.MatchString(n) {
			return 0, false
		}
		var out int
		if _, err := fmt.Sscanf(n, "%d", &out); err != nil {
			return 0, false
		}
		return out, true
	default:
		return 0, false
	}
}

func numericFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		var out float64
		if _, err := fmt.Sscanf(n, "%f", &out); err != nil {
			return 0, false
		}
		return out, true
	default:
		return 0, false
	}
}
