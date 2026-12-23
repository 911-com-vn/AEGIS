package selfimprove

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aegis/aegis/internal/factory/definition"
)

func siMapFS(files []definition.File) fstest.MapFS {
	m := fstest.MapFS{}
	for _, f := range files {
		m[f.Path] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	return m
}

func siFactoryYAML(xa string) []definition.File {
	content := "schemaVersion: 0.2.0\nname: demo\nrepositories: []\n"
	if xa != "" {
		content += xa
	}
	return []definition.File{{Path: "factory.yaml", Content: content}}
}

func TestSelfImprovementConfigValid(t *testing.T) {
	// AC1: definition without x-aegis stays disabled and spec-valid.
	cfg, errs := ParseConfig(siFactoryYAML(""))
	if errs != nil || cfg.Enabled || cfg.FailedRunThreshold != 25 || cfg.Mode != ModeConsole || cfg.ReviewerType != ReviewerAdmins {
		t.Fatalf("defaults wrong: cfg=%+v errs=%v", cfg, errs)
	}
	valid := `x-aegis:
  selfImprovement:
    mode: definition_pr
    failedRunThreshold: 7
    reviewerType: custom
    reviewerEmails: [reviewer@example.com]
    budgetUSD: 2.0
    regressionGate:
      enabled: true
      suiteSlug: implementation-bench
      maxCandidates: 2
      minScoreDelta: 0.05
      maxRegressions: 0
      evalBudgetUSD: 5.0
`
	cfg, errs = ParseConfig(siFactoryYAML(valid))
	if len(errs) > 0 {
		t.Fatalf("valid config rejected: %v", errs)
	}
	if !cfg.Enabled || cfg.Mode != ModeDefinitionPR || cfg.FailedRunThreshold != 7 || !cfg.RegressionGate.Enabled || cfg.RegressionGate.MaxCandidates != 2 {
		t.Fatalf("parsed config wrong: %+v", cfg)
	}
	full := append(siFactoryYAML(valid), definition.File{
		Path: "benchmarks/implementation-bench/suite.yaml", Content: "name: Implementation bench\n",
	})
	_, valDiags := definition.Validate(siMapFS(full), definition.Options{})
	// Full tree validation needs workers/blueprint; we only assert no x-aegis errors here.
	for _, d := range valDiags {
		if strings.Contains(d.Message, "selfImprovement") || strings.Contains(d.Message, "x-aegis") {
			t.Errorf("unexpected x-aegis diagnostic: %+v", d)
		}
	}
}

func TestSelfImprovementConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		xa   string
		want string
	}{
		{"bad mode", "x-aegis:\n  selfImprovement:\n    mode: auto_merge\n", "self_improvement.mode_invalid"},
		{"threshold 0", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    failedRunThreshold: 0\n", "self_improvement.threshold_out_of_range"},
		{"threshold 51", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    failedRunThreshold: 51\n", "self_improvement.threshold_out_of_range"},
		{"bad reviewer", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    reviewerType: everyone\n", "self_improvement.reviewer_type_invalid"},
		{"emails not custom", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    reviewerEmails: [a@example.com]\n", "self_improvement.reviewer_emails_only_custom"},
		{"bad email", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    reviewerType: custom\n    reviewerEmails: [not-an-email]\n", "self_improvement.reviewer_email_invalid"},
		{"gate missing suite", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    regressionGate:\n      enabled: true\n", "self_improvement.regression_gate_invalid"},
		{"gate maxCandidates 4", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    regressionGate:\n      enabled: true\n      suiteSlug: s\n      maxCandidates: 4\n", "self_improvement.regression_gate_invalid"},
		{"gate negative regressions", "x-aegis:\n  selfImprovement:\n    mode: console_proposal\n    regressionGate:\n      enabled: true\n      suiteSlug: s\n      maxRegressions: -1\n", "self_improvement.regression_gate_invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := ParseConfig(siFactoryYAML(tc.xa))
			found := false
			for _, e := range errs {
				if e == tc.want {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %q in %v", tc.want, errs)
			}
		})
	}
	_, errs := ValidateConfig(siFactoryYAML("x-aegis:\n  selfImprovement:\n    mode: definition_pr\n"),
		definition.Factory{Source: "managed"}, nil)
	if len(errs) != 1 || errs[0] != "self_improvement.definition_pr_unavailable" {
		t.Fatalf("want definition_pr_unavailable, got %v", errs)
	}
}

func TestScorerOptIn(t *testing.T) {
	files := append(siFactoryYAML(""),
		definition.File{Path: "scorers/test_quality/scorer.md", Content: "---\nx-aegis:\n  selfImprovement: true\n---\nbody\n"},
		definition.File{Path: "scorers/efficiency/scorer.md", Content: "---\nx-aegis:\n  selfImprovement: false\n---\nbody\n"},
		definition.File{Path: "scorers/plain/scorer.md", Content: "---\nname: plain\n---\nbody\n"},
	)
	got := ScorerOptIn(files)
	if len(got) != 1 || !got["test_quality"] {
		t.Fatalf("opt-in = %v", got)
	}
	cfg, errs := ValidateConfig(append(files, definition.File{Path: "scorers/bad/scorer.md",
		Content: "---\nx-aegis:\n  selfImprovement: {yes: 1}\n---\nbody\n"}), definition.Factory{Source: "managed"}, nil)
	_ = cfg
	found := false
	for _, e := range errs {
		if e == "self_improvement.scorer_optin_invalid" {
			found = true
		}
	}
	if !found {
		t.Fatalf("want scorer_optin_invalid, got %v", errs)
	}
}

func TestAgentGuidance(t *testing.T) {
	g := ParseAgentGuidance([]definition.File{{Path: "self-improvement/agent.md",
		Content: "---\nx-aegis: { engine: codex, model: gpt-5, runnerLabels: [linux] }\n---\nDiagnose harness\n"}})
	if g.Engine != "codex" || g.Model != "gpt-5" || len(g.RunnerLabels) != 1 || g.Body != "Diagnose harness" {
		t.Fatalf("guidance = %+v", g)
	}
}
