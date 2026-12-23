package definition

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

func minimalValidFS() fstest.MapFS {
	return fstest.MapFS{
		"factory.yaml": {Data: []byte(`schemaVersion: "0.2.0"
name: minimal-factory
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: gpt-5
x-vendor-note: allowed-foreign-extension
`)},
		"workers/foreman/worker.md": {Data: []byte(`---
workerRole: foreman
description: Coordinates work
---
You are the foreman.
`)},
	}
}

func TestValidateMinimalPureOFS(t *testing.T) {
	res, diags := Validate(minimalValidFS(), Options{})
	if !res.OK {
		t.Fatalf("expected valid minimal factory, got diagnostics: %+v", diags)
	}
	if res.ValidatorVersion != ValidatorVersion {
		t.Fatalf("expected ValidatorVersion=%s, got %s", ValidatorVersion, res.ValidatorVersion)
	}
	if res.SchemaVersion != "0.2.0" {
		t.Fatalf("expected SchemaVersion=0.2.0, got %s", res.SchemaVersion)
	}
	if len(res.SHA256) != 64 {
		t.Fatalf("expected 64-char sha256, got %q", res.SHA256)
	}
	if res.Summary.Name != "minimal-factory" || len(res.Summary.Workers) != 1 || res.Summary.Workers[0].Role != "foreman" {
		t.Fatalf("unexpected summary: %+v", res.Summary)
	}
}

func TestValidateFullWithXAegis(t *testing.T) {
	fsys := fstest.MapFS{
		"factory.yaml": {Data: []byte(`schemaVersion: "0.2.0"
name: full-factory
codeForges:
  - github
repositories:
  - owner: acme
    name: app
workerDefaults:
  runner: linux-default
  x-aegis:
    engine: claude
    profile: readonly
blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt:
        file: stages/triage.md
      x-aegis:
        taskClass: triage
        complexity: easy
      to:
        - stage: build
          when: needs implementation
        - stage: end
          when: no changes needed
    build:
      worker: dev
      start:
        to: impl
      stages:
        impl:
          worker: dev
          prompt: Implement the requested change.
          gates:
            review:
              prompt: Approve changes?
              outputs: approve | request_changes
              x-aegis:
                onApprove: end
                onChangesRequested: impl
          to: end
      to: end
x-aegis:
  workspaceId: ws_123
  alias: full-factory
  budget:
    maxUsdPerTask: 10
    maxRunsPerTask: 20
    maxDepth: 2
  scorerBudget:
    maxUsdPerTask: 2
  selfImprovement:
    mode: console_proposal
    failedRunThreshold: 5
    reviewerType: custom
    reviewerEmails:
      - lead@example.com
    budgetUSD: 25
  judgeDefaults:
    provider: anthropic
    model: claude-sonnet-4
    route: default
  evaluation:
    scorerBudgetUsd: 5
    benchmarkBudgetUsd: 20
    maxParallel: 2
  metrics:
    platformHourlyRateUSD: 120
    agentLogins:
      - foreman
`)},
		"stages/triage.md": {Data: []byte("Triage the incoming issue.\n")},
		"workers/foreman/worker.md": {Data: []byte(`---
workerRole: foreman
---
Lead the factory.
`)},
		"workers/dev/worker.md": {Data: []byte(`---
workerRole: implement
model: claude-sonnet-4
x-aegis:
  profile: readonly
  runnerLabels:
    - linux-default
---
Write clean Go code.
`)},
		"runners/linux-default.yaml": {Data: []byte(`platform:
  os: linux
  linux:
    dockerImage: ghcr.io/acme/worker:v1
`)},
		"webhooks/github-in.yaml": {Data: []byte(`authMode: signature
signatureScheme: github
secretName: GH_WEBHOOK_SECRET
deliveryIdHeader: X-GitHub-Delivery
`)},
		"automations/on-issue/automation.md": {Data: []byte(`---
worker: foreman
requiredRepos:
  - owner: acme
    name: app
triggers:
  - provider: github
    event: issue_created
x-aegis:
  budget:
    maxUsdPerTask: 3
---
Start triaging the issue.
`)},
		"scorers/quality/scorer.md": {Data: []byte(`---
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
  judge:
    provider: anthropic
    model: claude-sonnet-4
    route: eval
  selfImprovement: true
---
Check correctness, clarity, and tests.
`)},
		"benchmarks/smoke/suite.yaml": {Data: []byte(`name: Smoke Suite
worker: dev
configurations:
  - name: baseline
    workers:
      - worker: dev
        model: claude-sonnet-4
tasks:
  - fix-typo
`)},
		"benchmarks/smoke/tasks/fix-typo.yaml": {Data: []byte(`title: Fix typo
prompt: Fix the typo in README.
successCriteria: Typo is fixed.
startingRepoRefs:
  - github.com:acme/app@0123456789abcdef0123456789abcdef01234567
`)},
		"routers/default.yaml": {Data: []byte(`x-aegis:
  name: Default Router
  type: complexity
  default: claude-sonnet-4
  engine: claude
  reasoningLevel: medium
  routing:
    easy: claude-haiku-4
    medium: claude-sonnet-4
    hard: claude-opus-4
  rules:
    - when:
        taskClass: triage
      model: claude-haiku-4
      engine: claude
`)},
		"self-improvement/agent.md": {Data: []byte(`---
x-aegis:
  engine: claude
  model: claude-sonnet-4
  profile: readonly
---
Propose focused improvements.
`)},
	}

	res, diags := Validate(fsys, Options{WorkspaceID: "ws_123"})
	if !res.OK {
		t.Fatalf("expected valid full factory, got diagnostics: %+v", diags)
	}
	if len(res.Summary.Workers) != 2 || len(res.Summary.Scorers) != 1 || len(res.Summary.Automations) != 1 ||
		len(res.Summary.Runners) != 1 || len(res.Summary.BenchmarkSuites) != 1 || len(res.Summary.Webhooks) != 1 ||
		len(res.Summary.Routers) != 1 {
		t.Fatalf("unexpected full summary counts: %+v", res.Summary)
	}
}

func TestValidateSchemaErrorsAndLineNumbers(t *testing.T) {
	t.Run("unknown top-level field", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: demo
unknownKey: oops
repositories: []
workerDefaults: {}
`)}
		res, diags := Validate(fsys, Options{})
		if res.OK {
			t.Fatalf("expected error")
		}
		var found *Diagnostic
		for i := range diags {
			if diags[i].Code == ErrSchemaUnknownField && strings.Contains(diags[i].Message, "unknownKey") {
				found = &diags[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("expected E0301 for unknownKey, got: %+v", diags)
		}
		if found.Line != 3 {
			t.Fatalf("expected line 3 for unknownKey, got %d (%+v)", found.Line, *found)
		}
	})

	t.Run("wrong schemaVersion v1alpha1", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "v1alpha1"
name: demo
repositories: []
workerDefaults: {}
`)}
		_, diags := Validate(fsys, Options{})
		d := assertHasCode(t, diags, ErrSchemaVersion)
		if d.Line != 1 {
			t.Fatalf("expected line 1, got %d", d.Line)
		}
	})

	t.Run("unknown x-aegis key", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: demo
repositories: []
workerDefaults: {}
x-aegis:
  unknownExt: 123
`)}
		_, diags := Validate(fsys, Options{})
		d := assertHasCode(t, diags, ErrXAegisUnknownKey)
		if d.Line != 6 {
			t.Fatalf("expected line 6, got %d (%+v)", d.Line, d)
		}
	})

	t.Run("workspace mismatch", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: demo
repositories: []
workerDefaults: {}
x-aegis:
  workspaceId: ws_other
`)}
		_, diags := Validate(fsys, Options{WorkspaceID: "ws_expected"})
		assertHasCode(t, diags, ErrXAegisWorkspaceMismatch)
	})
}

func TestValidateRefsAndImports(t *testing.T) {
	fsys := fstest.MapFS{
		"factory.yaml": {Data: []byte(`schemaVersion: "0.2.0"
name: ref-test
repositories:
  - owner: acme
    name: app
workerDefaults:
  runner: missing-runner
  model: router:missing-router
blueprint:
  worker: foreman
  start:
    to: s1
  stages:
    s1:
      worker: missing-worker
      prompt:
        file: stages/missing.md
      to: end
`)},
		"workers/foreman/worker.md": {Data: []byte(`---
workerRole: foreman
requiredRepos:
  - owner: acme
    name: not-declared
spawnableBy:
  - ghost
---
Lead.
`)},
		"stages/unused.md": {Data: []byte("Not referenced.\n")},
		"imports/shared.yaml": {Data: []byte(`source: acme/shared@v1.0.0
workers:
  include:
    - helper
`)},
		"routers/ignored.yaml": {Data: []byte(`x-aegis:
  type: complexity
  default: gpt-5
`)},
	}

	_, diags := Validate(fsys, Options{})
	assertHasCode(t, diags, ErrRefRunnerMissing)
	assertHasCode(t, diags, ErrRefRouterMissing)
	assertHasCode(t, diags, ErrRefWorkerMissing)
	assertHasCode(t, diags, ErrStagePromptFile)
	assertHasCode(t, diags, ErrRefRepoNotDeclared)
	assertHasCode(t, diags, ErrSpawnableByUnknown)
	assertHasCode(t, diags, ErrSpawnableByWithBlueprint)
	assertHasCode(t, diags, ErrImportUnresolved)
	assertHasCode(t, diags, WarnStagePromptUnused)
	assertHasCode(t, diags, WarnExtensionGated)
}

func TestValidateSemanticRulesAndWarnings(t *testing.T) {
	t.Run("foreman count, nested scope, reachability, cycle", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml": {Data: []byte(`schemaVersion: "0.2.0"
name: bp-bad
repositories: []
workerDefaults: {}
blueprint:
  worker: dev
  start:
    to: loop
  stages:
    loop:
      worker: dev
      start:
        to: loop2
      stages:
        loop2:
          worker: dev
          prompt: nested
          to: loop2
      to: loop
`)},
			"workers/dev/worker.md": {Data: []byte(`---
workerRole: implement
---
Dev prompt
`)},
		}
		_, diags := Validate(fsys, Options{})
		assertHasCode(t, diags, ErrForemanCount)
		assertHasCode(t, diags, ErrStageEndUnreachable)
		assertHasCode(t, diags, ErrScopeContainmentCycle)
	})

	t.Run("scorer rubric, labels, budget warning, secret scan", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["workers/foreman/worker.md"] = &fstest.MapFile{Data: []byte(`---
workerRole: foreman
---
Never commit sk-abcdefghijklmnopqrstuvwxyz123456
`)}
		fsys["scorers/bad/scorer.md"] = &fstest.MapFile{Data: []byte(`---
name: Bad Scorer
workers:
  - foreman
labels:
  - value: a
    score: 0.9
  - value: a
    score: 0.8
passingScore: 0.5
---
`)}
		_, diags := Validate(fsys, Options{})
		assertHasCode(t, diags, WarnSecretLikeContent)
		assertHasCode(t, diags, WarnScorerBudgetDefaulted)
		assertHasCode(t, diags, ErrScorerRubricMissing)
		assertHasCode(t, diags, ErrScorerLabels)
	})

	t.Run("x-aegis conflict engine vs profile (L10)", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["workers/foreman/worker.md"] = &fstest.MapFile{Data: []byte(`---
workerRole: foreman
model: claude-sonnet-4
x-aegis:
  engine: claude
  profile: readonly
---
Lead.
`)}
		_, diags := Validate(fsys, Options{})
		assertHasCode(t, diags, ErrHarnessConflict)
		// Verify profile itself did not cause a conflict error.
		for _, d := range diags {
			if d.Code == ErrHarnessConflict && strings.Contains(d.Message, "profile") {
				t.Fatalf("x-aegis.profile must be allowed alongside core model per L10: %+v", d)
			}
		}
	})

	t.Run("benchmark bad sha and branch override", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["benchmarks/b1/suite.yaml"] = &fstest.MapFile{Data: []byte(`name: B1
worker: foreman
configurations:
  - name: cfg1
    workers:
      - worker: foreman
        model: gpt-5
        x-aegis:
          branch: feat/x
tasks:
  - t1
`)}
		fsys["benchmarks/b1/tasks/t1.yaml"] = &fstest.MapFile{Data: []byte(`title: T1
prompt: Do it
successCriteria: Done
startingRepoRefs:
  - github.com:acme/app@not-a-sha
`)}
		_, diags := Validate(fsys, Options{})
		assertHasCode(t, diags, ErrBenchmarkRepoSHA)
		assertHasCode(t, diags, ErrBenchmarkBranchOverride)
	})

	t.Run("max errors cap and truncation", func(t *testing.T) {
		fsys := minimalValidFS()
		var b strings.Builder
		b.WriteString("schemaVersion: \"0.2.0\"\nname: cap\nrepositories: []\nworkerDefaults: {}\n")
		for i := 0; i < 10; i++ {
			b.WriteString(fmt.Sprintf("bad_%d: true\n", i))
		}
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(b.String())}
		res, diags := Validate(fsys, Options{MaxErrors: 3})
		if !res.Truncated || len(diags) != 3 {
			t.Fatalf("expected truncated=true and 3 diags, got truncated=%v len=%d", res.Truncated, len(diags))
		}
	})

	t.Run("codeForge ambiguous", func(t *testing.T) {
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: multi-forge
codeForges:
  - github
  - gitlab
repositories:
  - owner: acme
    name: app
workerDefaults: {}
`)}
		_, diags := Validate(fsys, Options{})
		assertHasCode(t, diags, ErrCodeForgeAmbiguous)
	})
}
