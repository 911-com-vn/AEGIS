package approval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEmptyPolicyAsksForEverything(t *testing.T) {
	// Fail-closed default: with no rule, nothing runs unasked.
	var nilCfg *PolicyConfig
	if got := nilCfg.Evaluate("bash", "rm -rf /"); got != DecisionAsk {
		t.Fatalf("nil policy must ask, got %q", got)
	}
	empty := &PolicyConfig{}
	if got := empty.Evaluate("bash", "ls"); got != DecisionAsk {
		t.Fatalf("empty policy must ask, got %q", got)
	}
	if got := empty.Evaluate("any_tool_at_all", ""); got != DecisionAsk {
		t.Fatalf("an unknown tool must ask, got %q", got)
	}
}

func TestMostSpecificRuleWins(t *testing.T) {
	cfg := &PolicyConfig{Rules: []PermissionRule{
		{Name: "any-allow", Tool: "*", Decision: DecisionAllow},
		{Name: "bash-ask", Tool: "bash", Decision: DecisionAsk},
		{Name: "bash-rm-deny", Tool: "bash", Match: "rm -rf", Decision: DecisionDeny},
	}}
	if got := cfg.Evaluate("read_file", "anything"); got != DecisionAllow {
		t.Fatalf("the any-tool rule should apply, got %q", got)
	}
	if got := cfg.Evaluate("bash", "ls -la"); got != DecisionAsk {
		t.Fatalf("the tool rule beats the wildcard, got %q", got)
	}
	if got := cfg.Evaluate("bash", "sudo rm -rf /var"); got != DecisionDeny {
		t.Fatalf("the tool+match rule is the most specific, got %q", got)
	}
}

func TestDenyBeatsAllowAtEqualSpecificity(t *testing.T) {
	// Order must not matter: whichever way the operator wrote them down, the
	// safer answer is the one that is returned.
	forward := &PolicyConfig{Rules: []PermissionRule{
		{Name: "a", Tool: "bash", Decision: DecisionAllow},
		{Name: "d", Tool: "bash", Decision: DecisionDeny},
	}}
	backward := &PolicyConfig{Rules: []PermissionRule{
		{Name: "d", Tool: "bash", Decision: DecisionDeny},
		{Name: "a", Tool: "bash", Decision: DecisionAllow},
	}}
	if got := forward.Evaluate("bash", "x"); got != DecisionDeny {
		t.Fatalf("deny must win regardless of order, got %q", got)
	}
	if got := backward.Evaluate("bash", "x"); got != DecisionDeny {
		t.Fatalf("deny must win regardless of order, got %q", got)
	}
	// ask beats allow for the same reason.
	cfg := &PolicyConfig{Rules: []PermissionRule{
		{Name: "a", Tool: "bash", Decision: DecisionAllow},
		{Name: "q", Tool: "bash", Decision: DecisionAsk},
	}}
	if got := cfg.Evaluate("bash", "x"); got != DecisionAsk {
		t.Fatalf("ask must beat allow, got %q", got)
	}
}

func TestRuleForAnotherToolDoesNotApply(t *testing.T) {
	cfg := &PolicyConfig{Rules: []PermissionRule{
		{Name: "only-read", Tool: "read_file", Decision: DecisionAllow},
	}}
	if got := cfg.Evaluate("bash", "ls"); got != DecisionAsk {
		t.Fatalf("a rule for another tool must not leak, got %q", got)
	}
	if got := cfg.Evaluate("read_file", "x"); got != DecisionAllow {
		t.Fatalf("the matching tool should be allowed, got %q", got)
	}
}

func TestMatchIsCaseSensitive(t *testing.T) {
	// Documented on purpose: a shell treats RM -RF and rm -rf as different
	// commands, so a deny rule must name the case that actually runs.
	cfg := &PolicyConfig{Rules: []PermissionRule{
		{Name: "deny-rm", Tool: "bash", Match: "rm -rf", Decision: DecisionDeny},
	}}
	if got := cfg.Evaluate("bash", "rm -rf /tmp/x"); got != DecisionDeny {
		t.Fatalf("lower-case match should apply, got %q", got)
	}
	if got := cfg.Evaluate("bash", "RM -RF /tmp/x"); got != DecisionAsk {
		t.Fatalf("upper case is a different command and must not match, got %q", got)
	}
}

func TestWildcardWithMatchAppliesToEveryTool(t *testing.T) {
	cfg := &PolicyConfig{Rules: []PermissionRule{
		{Name: "no-secrets", Tool: "*", Match: ".ssh/id_rsa", Decision: DecisionDeny},
	}}
	if got := cfg.Evaluate("bash", "cat ~/.ssh/id_rsa"); got != DecisionDeny {
		t.Fatalf("wildcard+match should deny, got %q", got)
	}
	if got := cfg.Evaluate("some_other_tool", "read ~/.ssh/id_rsa"); got != DecisionDeny {
		t.Fatalf("wildcard should cover any tool, got %q", got)
	}
	if got := cfg.Evaluate("bash", "ls"); got != DecisionAsk {
		t.Fatalf("a non-matching command falls through to ask, got %q", got)
	}
}

func TestValidateRejectsBadConfig(t *testing.T) {
	cases := []struct {
		name string
		cfg  *PolicyConfig
	}{
		{"missing tool", &PolicyConfig{Rules: []PermissionRule{{Name: "x", Decision: DecisionAllow}}}},
		{"blank tool", &PolicyConfig{Rules: []PermissionRule{{Name: "x", Tool: "   ", Decision: DecisionAllow}}}},
		{"bad decision", &PolicyConfig{Rules: []PermissionRule{{Name: "x", Tool: "bash", Decision: "maybe"}}}},
		{"empty decision", &PolicyConfig{Rules: []PermissionRule{{Name: "x", Tool: "bash"}}}},
		{"duplicate name", &PolicyConfig{Rules: []PermissionRule{
			{Name: "dup", Tool: "bash", Decision: DecisionAllow},
			{Name: "dup", Tool: "read_file", Decision: DecisionAllow},
		}}},
	}
	for _, tc := range cases {
		if err := tc.cfg.Validate(); err == nil {
			t.Fatalf("%s: Validate must reject this config", tc.name)
		}
	}
	good := &PolicyConfig{Rules: []PermissionRule{
		{Name: "ok", Tool: "bash", Decision: DecisionAllow},
		{Tool: "*", Decision: DecisionAsk},
	}}
	if err := good.Validate(); err != nil {
		t.Fatalf("a valid config must pass, got %v", err)
	}
}

func TestLoadPolicyConfigFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aegis_permissions.yaml")
	body := `rules:
  - name: allow-reads
    tool: read_file
    decision: ALLOW
  - name: deny-destructive
    tool: bash
    match: "rm -rf"
    decision: deny
  - name: ask-the-rest
    tool: "*"
    decision: ask
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadPolicyConfig(path)
	if err != nil {
		t.Fatalf("LoadPolicyConfig: %v", err)
	}
	if len(cfg.Rules) != 3 {
		t.Fatalf("expected 3 rules, got %d", len(cfg.Rules))
	}
	// Normalisation happened during load, so a config written in upper case
	// still behaves.
	if got := cfg.Evaluate("read_file", "x"); got != DecisionAllow {
		t.Fatalf("ALLOW should have been normalised, got %q", got)
	}
	if got := cfg.Evaluate("bash", "rm -rf /"); got != DecisionDeny {
		t.Fatalf("deny rule should apply, got %q", got)
	}
	if got := cfg.Evaluate("unknown_tool", "x"); got != DecisionAsk {
		t.Fatalf("fallback should be ask, got %q", got)
	}
}

func TestLoadPolicyConfigRejectsAnInvalidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	body := "rules:\n  - name: x\n    tool: bash\n    decision: sometimes\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPolicyConfig(path); err == nil {
		t.Fatal("an invalid decision must fail at load, not at the first tool call")
	}
}

func TestLoadPolicyConfigMissingFileIsNotAnError(t *testing.T) {
	// Deployments that have not adopted the file must keep working, and the
	// empty policy they get asks for everything.
	cfg, err := LoadPolicyConfig(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("a missing policy file must not be an error, got %v", err)
	}
	if got := cfg.Evaluate("bash", "ls"); got != DecisionAsk {
		t.Fatalf("missing file must yield the fail-closed policy, got %q", got)
	}
}

func TestDecisionNormalize(t *testing.T) {
	for in, want := range map[string]Decision{
		"ALLOW":    DecisionAllow,
		" allow ":  DecisionAllow,
		"Deny":     DecisionDeny,
		"ASK":      DecisionAsk,
		"nonsense": Decision("nonsense"),
		"":         Decision(""),
	} {
		if got := Decision(in).Normalize(); got != want {
			t.Fatalf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}
