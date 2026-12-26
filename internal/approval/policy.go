package approval

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Declarative permission policy (arch §10.5).
//
// Adopted from Claude Managed Agents, which lets an agent be defined with a
// per-toolset permission_policy (always_allow / always_ask) and defaults MCP
// toolsets to always_ask so that "new tools added to an MCP server do not
// execute in your application without approval". AEGIS could already ask a
// human at run time, but had no way to declare the answer ahead of time, so
// every invocation of a trusted tool cost a prompt.
//
// This evaluator sits BEFORE the runtime approval flow: it decides whether a
// tool invocation should be allowed outright, sent to a human, or refused. It
// does not replace the runtime approval, which remains the system of record for
// what a human actually decided.
//
// Configuration mirrors LoadRoutingConfig: a YAML file, parsed and validated at
// load time so a typo can never silently become an allow.

// Decision is the outcome of evaluating a tool invocation.
type Decision string

const (
	// DecisionAllow means run it without asking anyone.
	DecisionAllow Decision = "allow"
	// DecisionAsk means route it to the approval flow.
	DecisionAsk Decision = "ask"
	// DecisionDeny means refuse it outright, without offering a prompt.
	DecisionDeny Decision = "deny"
)

// PermissionRule is one declarative rule.
//
//   - Tool     the tool this rule applies to, or "*" for any tool.
//   - Match    optional substring the command line must contain. Case
//     sensitive on purpose: a shell treats RM -RF and rm -rf as different
//     commands, so a deny rule must be written in the case that will
//     actually run.
//   - Decision what to do when the rule matches.
type PermissionRule struct {
	Name     string   `yaml:"name"`
	Tool     string   `yaml:"tool"`
	Match    string   `yaml:"match,omitempty"`
	Decision Decision `yaml:"decision"`
}

// PolicyConfig is the parsed aegis_permissions.yaml.
type PolicyConfig struct {
	Rules []PermissionRule `yaml:"rules"`
}

// specificity scores how targeted a matching rule is. Higher wins.
//
//	3  names the tool AND constrains the command
//	2  names the tool
//	1  applies to any tool
func (r PermissionRule) specificity() int {
	s := 1
	if r.Tool != "" && r.Tool != "*" {
		s = 2
	}
	if strings.TrimSpace(r.Match) != "" {
		s++
	}
	return s
}

func (r PermissionRule) matches(tool, command string) bool {
	if r.Tool != "*" && r.Tool != tool {
		return false
	}
	if m := strings.TrimSpace(r.Match); m != "" && !strings.Contains(command, m) {
		return false
	}
	return true
}

// decisionRank breaks ties between equally specific rules. Refusing is safer
// than asking and asking is safer than allowing, so deny > ask > allow.
func decisionRank(d Decision) int {
	switch d {
	case DecisionDeny:
		return 3
	case DecisionAsk:
		return 2
	case DecisionAllow:
		return 1
	}
	return 0
}

// Evaluate resolves a tool invocation to a decision.
//
// Ordering, stated explicitly because it is the whole contract:
//
//  1. Only rules whose Tool matches (exactly, or "*") and whose Match is a
//     substring of command are considered.
//  2. The most specific matching rule wins.
//  3. Among equally specific rules, deny beats ask beats allow.
//  4. With NO matching rule the answer is DecisionAsk. This is the fail-closed
//     default: a tool nobody has written a rule for, including a tool added to
//     a server after the policy was written, must not run unasked.
func (c *PolicyConfig) Evaluate(tool, command string) Decision {
	if c == nil || len(c.Rules) == 0 {
		return DecisionAsk
	}
	best := DecisionAsk
	bestSpec := 0
	bestRank := 0
	found := false

	for _, r := range c.Rules {
		if !r.matches(tool, command) {
			continue
		}
		spec := r.specificity()
		rank := decisionRank(r.Decision)
		if !found || spec > bestSpec || (spec == bestSpec && rank > bestRank) {
			found = true
			best = r.Decision
			bestSpec = spec
			bestRank = rank
		}
	}
	if !found {
		return DecisionAsk
	}
	return best
}

// Normalize lower-cases and trims a decision so "ALLOW" in a config file is
// accepted rather than silently rejected.
func (d Decision) Normalize() Decision {
	return Decision(strings.ToLower(strings.TrimSpace(string(d))))
}

// Validate reports the first problem with the policy. LoadPolicyConfig runs it,
// so a malformed rule fails at startup instead of at the first tool call.
func (c *PolicyConfig) Validate() error {
	if c == nil {
		return nil
	}
	seen := map[string]bool{}
	for i, r := range c.Rules {
		where := fmt.Sprintf("rules[%d]", i)
		if r.Name != "" {
			where = fmt.Sprintf("rules[%d] (%s)", i, r.Name)
			if seen[r.Name] {
				return fmt.Errorf("approval/policy: duplicate rule name %q", r.Name)
			}
			seen[r.Name] = true
		}
		if strings.TrimSpace(r.Tool) == "" {
			return fmt.Errorf("approval/policy: %s has no tool (use %q to match any)", where, "*")
		}
		switch r.Decision.Normalize() {
		case DecisionAllow, DecisionAsk, DecisionDeny:
		default:
			return fmt.Errorf("approval/policy: %s has invalid decision %q (want allow, ask or deny)", where, r.Decision)
		}
	}
	return nil
}

// LoadPolicyConfig reads, parses and validates the YAML policy at path.
//
// A missing file is NOT an error: it yields an empty policy, which asks for
// every tool. Deployments that have not adopted the file therefore keep the
// behaviour they had before it existed.
func LoadPolicyConfig(path string) (*PolicyConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &PolicyConfig{}, nil
		}
		return nil, fmt.Errorf("read permission policy: %w", err)
	}
	return parsePolicyConfig(data)
}

func parsePolicyConfig(data []byte) (*PolicyConfig, error) {
	var cfg PolicyConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse permission policy: %w", err)
	}
	// Normalise before validating so "ALLOW" and " allow " both work.
	for i := range cfg.Rules {
		cfg.Rules[i].Decision = cfg.Rules[i].Decision.Normalize()
		cfg.Rules[i].Tool = strings.TrimSpace(cfg.Rules[i].Tool)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}
