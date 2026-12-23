package definition

import (
	"testing"
	"testing/fstest"
)

func hasDiagCode(diags []Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

// TestXAegisF17RegistryKeys guards the x-aegis keys added with F17 W13-W15:
// isolation and egressBroker (factory/workerDefaults/worker), plus router rule
// tier and when.complexity (hybrid local/cloud routing).
func TestXAegisF17RegistryKeys(t *testing.T) {
	fsys := minimalValidFS()
	fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: f17-registry
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: gpt-5
  x-aegis:
    isolation: gvisor
    egressBroker:
      enabled: false
      enforceNetworkPolicy: true
x-aegis:
  isolation: gvisor
  egressBroker:
    enabled: true
    injectCredentials: true
`)}
	fsys["workers/dev/worker.md"] = &fstest.MapFile{Data: []byte(`---
workerRole: implement
x-aegis:
  isolation: microvm
  egressBroker:
    enabled: true
---
Implement the change.
`)}
	fsys["routers/default.yaml"] = &fstest.MapFile{Data: []byte(`x-aegis:
  name: Default
  type: complexity
  default: claude-sonnet-4-6
  engine: claude
  routing:
    easy: claude-haiku-4-5
    medium: claude-sonnet-4-6
    hard: claude-opus-4-6
  rules:
    - when: { taskClass: docs, complexity: easy }
      engine: deepseek
      model: local-slm-14b
      tier: local
    - when: { stage: [review, verify] }
      engine: codex
      model: gpt-5.3-codex
      reasoningLevel: high
      tier: cloud
`)}

	res, diags := Validate(fsys, Options{})
	if !res.OK {
		t.Fatalf("expected valid F17 x-aegis definition, got: %+v", diags)
	}
}

// TestXAegisF18F20RegistryKeys guards the x-aegis keys added with F18 B6/B8
// (scorer evaluator/rules, evaluation.practiceClone) and F20 D9
// (selfImprovement.regressionGate).
func TestXAegisF18F20RegistryKeys(t *testing.T) {
	fsys := minimalValidFS()
	fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: f18-registry
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: gpt-5
  x-aegis:
    isolation: container
x-aegis:
  isolation: container
  evaluation:
    benchmarkBudgetUsd: 10
    maxParallel: 2
    practiceClone:
      enabled: true
      templateDb: aegis_bench_tpl
  selfImprovement:
    mode: console_proposal
    regressionGate:
      enabled: true
      suiteSlug: smoke
      maxCandidates: 2
      minScoreDelta: 0.05
      maxRegressions: 0
      evalBudgetUSD: 5
`)}
	fsys["workers/dev/worker.md"] = &fstest.MapFile{Data: []byte(`---
workerRole: implement
---
Implement the change.
`)}
	fsys["scorers/quality/scorer.md"] = &fstest.MapFile{Data: []byte(`---
name: Code Quality
workers:
  - dev
labels:
  - value: pass
    score: 1
  - value: fail
    score: 0
passingScore: 0.7
x-aegis:
  evaluator:
    mode: deterministic
    rules:
      - type: regex_match
        pattern: "^PASS$"
---
Check correctness.
`)}
	fsys["scorers/qualitative/scorer.md"] = &fstest.MapFile{Data: []byte(`---
name: Qualitative
workers:
  - dev
labels:
  - value: pass
    score: 1
  - value: fail
    score: 0
passingScore: 0.7
x-aegis:
  evaluator:
    mode: llm
---
Judge readability.
`)}
	fsys["benchmarks/smoke/suite.yaml"] = &fstest.MapFile{Data: []byte(`name: Smoke Suite
worker: dev
configurations:
  - name: baseline
    workers:
      - worker: dev
        model: claude-sonnet-4
tasks:
  - fix-typo
`)}
	fsys["benchmarks/smoke/tasks/fix-typo.yaml"] = &fstest.MapFile{Data: []byte(`title: Fix typo
prompt: Fix the typo in README.
successCriteria: Typo is fixed.
startingRepoRefs:
  - github.com:acme/app@0123456789abcdef0123456789abcdef01234567
`)}

	res, diags := Validate(fsys, Options{})
	if !res.OK {
		t.Fatalf("expected valid F18/F20 x-aegis definition, got: %+v", diags)
	}
}

// TestXAegisF17F18F20RegistryValidation verifies the new keys are not merely
// allow-listed: enum, type and cross-reference checks must reject bad shapes.
func TestXAegisF17F18F20RegistryValidation(t *testing.T) {
	t.Run("F17 isolation enum", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-iso
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  isolation: docker
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F17 egressBroker boolean field type", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-egress
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  egressBroker:
    enabled: "yes"
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F17 router rule tier enum", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-router-tier
repositories: []
workerDefaults:
  model: gpt-5
x-aegis: {}
`)}
		fsys["routers/default.yaml"] = &fstest.MapFile{Data: []byte(`x-aegis:
  type: prompt
  default: claude-sonnet-4-6
  rules:
    - when: { taskClass: docs }
      model: local-slm-14b
      tier: edge
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrRouterRuleInvalid) {
			t.Fatalf("expected %s, got %+v", ErrRouterRuleInvalid, diags)
		}
	})

	t.Run("F18 deterministic requires rules", func(t *testing.T) {
		fsys := scorerRegistryFS("  evaluator:\n    mode: deterministic\n")
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 evaluator must be an object", func(t *testing.T) {
		fsys := scorerRegistryFS("  evaluator: deterministic\n")
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 evaluator mode enum", func(t *testing.T) {
		fsys := scorerRegistryFS("  evaluator:\n    mode: hybrid\n")
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 deterministic rule type enum", func(t *testing.T) {
		fsys := scorerRegistryFS("  evaluator:\n    mode: deterministic\n    rules:\n      - type: magic\n")
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 deterministic regex_match pattern must compile", func(t *testing.T) {
		fsys := scorerRegistryFS("  evaluator:\n    mode: deterministic\n    rules:\n      - type: regex_match\n        pattern: \"([unclosed\"\n")
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 practiceClone enabled requires templateDb", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-clone
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  evaluation:
    practiceClone:
      enabled: true
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 practiceClone templateDb SQL-safe identifier", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-clone-name
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  evaluation:
    practiceClone:
      enabled: true
      templateDb: "aegis; DROP DATABASE prod"
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F18 practiceClone unknown key", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-clone-key
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  evaluation:
    practiceClone:
      enabled: false
      bogus: 1
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrXAegisUnknownKey) {
			t.Fatalf("expected %s, got %+v", ErrXAegisUnknownKey, diags)
		}
	})

	t.Run("F20 regressionGate suite must exist when enabled", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-gate-suite
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  selfImprovement:
    mode: console_proposal
    regressionGate:
      enabled: true
      suiteSlug: does-not-exist
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F20 regressionGate maxCandidates bounds", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-gate-candidates
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  selfImprovement:
    mode: console_proposal
    regressionGate:
      enabled: true
      suiteSlug: smoke
      maxCandidates: 4
`)}
		fsys["benchmarks/smoke/suite.yaml"] = &fstest.MapFile{Data: []byte(`name: Smoke Suite
worker: dev
configurations:
  - name: baseline
    workers:
      - worker: dev
        model: claude-sonnet-4
tasks:
  - fix-typo
`)}
		fsys["benchmarks/smoke/tasks/fix-typo.yaml"] = &fstest.MapFile{Data: []byte(`title: Fix typo
prompt: Fix the typo in README.
successCriteria: Typo is fixed.
startingRepoRefs:
  - github.com:acme/app@0123456789abcdef0123456789abcdef01234567
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F20 regressionGate negative maxRegressions", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bad-gate-regressions
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  selfImprovement:
    mode: console_proposal
    regressionGate:
      enabled: false
      maxRegressions: -1
`)}
		_, diags := Validate(fsys, Options{})
		if !hasDiagCode(diags, ErrExtensionShape) {
			t.Fatalf("expected %s, got %+v", ErrExtensionShape, diags)
		}
	})

	t.Run("F20 regressionGate dormant with unknown suite is allowed", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: dormant-gate
repositories: []
workerDefaults:
  model: gpt-5
x-aegis:
  selfImprovement:
    mode: console_proposal
    regressionGate:
      enabled: false
      suiteSlug: not-there-yet
`)}
		res, diags := Validate(fsys, Options{})
		if !res.OK {
			t.Fatalf("expected disabled regressionGate to be accepted, got %+v", diags)
		}
	})
}

func scorerRegistryFS(xAegisBody string) fstest.MapFS {
	fsys := minimalValidFS()
	fsys["workers/dev/worker.md"] = &fstest.MapFile{Data: []byte(`---
workerRole: implement
---
Implement the change.
`)}
	fsys["scorers/quality/scorer.md"] = &fstest.MapFile{Data: []byte(`---
name: Code Quality
workers:
  - dev
labels:
  - value: pass
    score: 1
  - value: fail
    score: 0
passingScore: 0.7
x-aegis:
` + xAegisBody + `---
Check correctness.
`)}
	return fsys
}
