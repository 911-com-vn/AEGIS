# F12 — TeamAI-Inspired Improvements Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship the ten TeamAI-inspired improvements (D1–D10) per ADR-0003 + design supplement `2026-09-09-aegis-f12-teamai-learnings-design.md`.

**Architecture:** Each decision extends an existing F3/F6/F7/F10/F11 component. No new top-level services; additive only. New leaf package `internal/redact` for D5 (replaces the predicate-only `Blocked` with a real `Redact` transform). New sub-package `internal/knowledge/maintenance/` for D9. New `aegis_interceptors.yaml` config for D7.

**Tech Stack:** Go 1.27.1, Node 22 (for the F7 interceptor wiring), `yaml.v3` (unmarshaling for D7), `nhooyr.io/websocket` already vendored, `prometheus/client_golang` (already in go.mod).

**Spec:** `docs/superpowers/specs/2026-09-09-aegis-f12-teamai-learnings-design.md`
**ADR:** `docs/adr/0003-teamai-learnings.md`

---

## Global Constraints

- Go 1.27.1; matches the rest of AEGIS
- One commit per task; conventional commits
- T9 lint: no org-names in any new file
- All existing tests must remain green (16 packages under `-race`)
- D5 BLOCKED on the audit async-drop fix (Precondition in design
  supplement, lines 42-54). If that hasn't landed, D5 must be skipped
  or the precondition must be addressed first as a sub-task
- D7 distribution is via NATS subject
  `aegis.v1.<ws>.interceptor.policy`, NOT a free-form `command:`
  string (the explicit anti-principle in ADR-0003)
- The original F2 lane classifier was rendered inert by over-tuned
  keyword scoring; the D6 precheck avoids that pattern by
  conditioning ONLY on `wsHasKnowledge` and `len(prompt) >= MIN_LEN`

---

## File Structure

```
internal/redact/redact.go                          D5 (NEW leaf pkg)
internal/redact/redact_test.go

internal/knowledge/friction.go                    D1
internal/knowledge/friction_test.go
internal/knowledge/gap.go                         D8
internal/knowledge/gap_test.go
internal/knowledge/grounding_gate.go              D6
internal/knowledge/grounding_gate_test.go
internal/knowledge/maintenance/confidence.go      D9
internal/knowledge/maintenance/lifecycle.go
internal/knowledge/maintenance/lifecycle_test.go

internal/metrics/interventions.go                 D4
internal/metrics/interventions_test.go

internal/capability/roles.go                      D3
internal/capability/roles_test.go
internal/authz/intersect.go                       (extend; D3)
internal/authz/intersect_test.go                 (extend; D3)

internal/knowledge/codegraph.go                   D2
internal/knowledge/codegraph_test.go
internal/router/http_router.go                    (extend; D2)
internal/router/grounding.go                      (extend; D2)

internal/router/interceptor_config.go            D7
internal/router/interceptor_config_test.go
deploy/aegis_interceptors.yaml                    D7
node-daemon/interceptors/registry.mjs            (extend; D7)
node-daemon/test-fixtures/interceptor_policy_test.mjs
docs/architecture/interceptor-matrix.md           D10
tests/unit/gateway/interceptor_matrix_test.go    D10

db/migrations/0010_knowledge_lifecycle.sql        D9
```

---

## Preflight Scan

| Pair | Producer → Consumer | Finding | Ruling |
|---|---|---|---|
| Task 1 (D1 friction) → Task 2 (D8 gap) | Both write to the same `run.friction` event; D1 should ship first so the wire format exists | sequential | ✓ |
| Task 1 + Task 2 (events) → Task 4 (D5 redact) | Redaction is applied to whatever the audit middleware appends; needs the audit async-drop fix (Precondition) | depends | ✓ if precond fixed first |
| Task 5 (D6 precheck) → existing router | `NeedsGrounding` is called BEFORE `prov.Retrieve`; if it returns false, skip the call entirely | sequential | ✓ |
| Task 6 (D4 counter) → existing observability | The `Registry` is constructed in `cmd/gatewayd/main.go`; new counter must be added to that struct, not to `promauto` | depends | ✓ |
| Task 7 (D3 roles) → existing capability attenuation | `AttenuateStrings` lives in the F6 attenuation module; wire in `capability.roles.go` | sequential | ✓ |
| Task 8 (D9 lifecycle) → existing knowledge | The migration adds columns; `Confidence` re-ranks retrieval | depends | ✓ |
| Task 9 (D2 codegraph) → existing router | `JoinGroundingWithSources` is called by the router's existing `prov.Retrieve` path | sequential | ✓ |
| Task 10 (D7 policy) → existing F7 | The policy replaces the per-node config; allowlist enforced in `node-daemon/interceptors/registry.mjs` | sequential | ✓ |
| Task 11 (D10 matrix) → existing factory | The matrix is a test artifact; CI fails if the factory changes without updating the matrix | depends on Tasks 9+10 | ✓ |

---

## Known risks

1. **D5 depends on the audit async-drop fix.** If `internal/audit/middleware.go:55-57` still swallows errors with a request-scoped ctx, redaction is untestable in production. The preflight in Task 0 must check this and address it as part of Task 4 if not already fixed.
2. **D2 backend choice.** Reuse GitNexus (default, no new native toolchain) vs. tree-sitter adapter. The plan assumes GitNexus. If GitNexus is unavailable, the provider degrades to Noop.
3. **D4 cardinality.** `workspace_id` is bounded by tenant count. If workspace count grows beyond ~10k, drop it to `lane` + `kind` and keep per-workspace attribution in the ledger.
4. **D7 distribution must use signed policy.** An unsigned policy is rejected by the node. The plan includes a simple HMAC-SHA256 signature with a shared key; production uses an ed25519 key.
5. **D9 writeback threshold.** The `0.05` confidence delta threshold must be configurable to retune later. Default 0.05.

---

## Task 0: Preflight — verify F0–F11 + P0 + P1 green; confirm D5 precondition

**Files:** none (verification only)

- [ ] **Step 1: Run the full test suite**
```bash
go test -race -count=1 ./... 2>&1 | grep -E "FAIL|ok" | tail -5
```
Expected: 16 packages green.

- [ ] **Step 2: Verify D5 precondition**
```bash
grep -n "go func\|fire-and-forget" internal/audit/middleware.go
```
If the audit append is still async with a swallowed error, address it
as a sub-task of Task 4 (D5) before shipping D5 itself.

- [ ] **Step 3: Check GitNexus availability for D2**
```bash
ls .codegraph/blast_radius.json 2>&1 | head -3
```
If absent, D2 falls back to a noop `CodegraphProvider`. The plan
proceeds either way.

- [ ] **Step 4: No commits; proceed to Task 1.**

---

## Task 1: D1 — Friction-based knowledge capture

**Files:**
- Create: `internal/knowledge/friction.go`
- Create: `internal/knowledge/friction_test.go`
- Modify: `internal/knowledge/auto_compound.go` (consume `GapSignal` in `ShouldCapture`)
- Modify: `node-daemon/interceptors/wrapper.mjs` (publish `run.friction` event)

- [ ] **Step 1: Write `internal/knowledge/friction.go`** per spec §D1 (verbatim from design):

```go
package knowledge

import "time"

// FrictionSignal is a per-run accumulation of human-intervention
// events. Populated by the F7 interceptor + node-daemon hook layer;
// consumed by the knowledge capture gate (D1 + D8).
type FrictionSignal struct {
	Interruptions int `json:"interruptions"`
	Corrections   int `json:"corrections"`
	DeniedTools   int `json:"denied_tools"`
	FailedRetries int `json:"failed_retries"`
}

// Per-signal weights, deliberately BELOW the default threshold so
// no single signal can fire capture alone.
const (
	weightInterruption = 0.25
	weightCorrection   = 0.20
	weightDeniedTool   = 0.30
	frictionCap        = 2.0
)

func retryPoints(n int) float64 {
	switch {
	case n >= 10: return 0.50
	case n >= 5:  return 0.30
	case n >= 3:  return 0.15
	default:     return 0
	}
}

func FrictionScore(s FrictionSignal) float64 {
	total := float64(s.Interruptions)*weightInterruption +
		float64(s.Corrections)*weightCorrection +
		float64(s.DeniedTools)*weightDeniedTool +
		retryPoints(s.FailedRetries)
	if total > frictionCap { total = frictionCap }
	return total
}

// GapSignal is added by D8 (next task) and combined with FrictionScore
// here. The capture threshold is the sum of the two.
type GapSignal struct {
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	TopScore  float64 `json:"top_score"`
	Succeeded bool    `json:"succeeded"`
}
func GapAdjustment(g GapSignal) float64 {
	if g.Hits+g.Misses == 0 { return 0 }
	adj := 0.0
	switch {
	case g.Hits == 0:            adj += 0.35
	case g.TopScore < 0.45:      adj += 0.15
	}
	if g.Succeeded && g.Hits > 0 { adj -= 0.20 }
	return adj
}

func ShouldCapture(s FrictionSignal, g GapSignal, threshold float64) bool {
	return FrictionScore(s)+GapAdjustment(g) >= threshold
}
```

- [ ] **Step 2: Tests** (verbatim from spec acceptance): `FrictionScore` per weight, tier boundaries at n=2/3/5/10, cap; `ShouldCapture` per calibration row; 0-friction run does NOT compound.

- [ ] **Step 3: F7 wrapper hook** publishes `aegis.v1.<ws>.run.friction` carrying the FrictionSignal at run end.

- [ ] **Step 4: `internal/knowledge/auto_compound.go` `ShouldAutoCompound` accepts a `GapSignal` and combines with FrictionScore for the final decision (separate function `ShouldCapture`).

- [ ] **Step 5: Commit**
```bash
git add internal/knowledge/friction.go internal/knowledge/friction_test.go node-daemon/interceptors/wrapper.mjs internal/knowledge/auto_compound.go
git commit -m "feat(knowledge): D1 friction-based knowledge capture (ADR-0003)"
```

---

## Task 2: D8 — Knowledge-gap feedback loop

**Files:**
- Create: `internal/knowledge/gap.go`
- Create: `internal/knowledge/gap_test.go`
- Modify: `internal/knowledge/guard.go` (record `GapSignal` per `Retrieve` call; metrics export)
- Modify: `internal/metrics/prometheus.go` (add `aegis_knowledge_recall_total{workspace_id,result}` counter)

- [ ] **Step 1: `gap.go`** per spec §D8:

```go
package knowledge

type GapSignal struct {
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	TopScore  float64 `json:"top_score"`
	Succeeded bool    `json:"succeeded"`
}

const (
	gapAllMissBonus      = 0.35
	gapLowScoreBonus     = 0.15
	gapLowScoreCutoff    = 0.45
	gapSuccessDownweight = 0.20
)

func GapAdjustment(g GapSignal) float64 { /* see spec */ }
```

- [ ] **Step 2: `guard.go` records GapSignal** on every `Retrieve` call (in-memory per-`run_id` ring buffer; never blocks or fails the retrieve path).

- [ ] **Step 3: Metric** `aegis_knowledge_recall_total{workspace_id,result="hit"|"miss"}` is a CounterVec registered on the `Registry` (NOT `promauto`).

- [ ] **Step 4: Tests** per spec §D8 acceptance.

- [ ] **Step 5: Commit**
```bash
git add internal/knowledge/gap.go internal/knowledge/gap_test.go internal/knowledge/guard.go internal/metrics/prometheus.go
git commit -m "feat(knowledge): D8 knowledge-gap feedback loop (recall hit/miss + capture adjustment)"
```

---

## Task 3: D6 — Relevance precheck for Step-0 grounding

**Files:**
- Create: `internal/knowledge/grounding_gate.go`
- Create: `internal/knowledge/grounding_gate_test.go`
- Modify: `internal/router/http_router.go` (call `NeedsGrounding` before `prov.Retrieve`)

- [ ] **Step 1: `grounding_gate.go`** per spec §D6:

```go
package knowledge

import "strings"

const GroundingMinLen = 40 // configurable via env

// wsHasKnowledge is a per-workspace boolean cached and refreshed on
// ingest. F12 does not implement the cache (F12.1+) — the caller passes
// the current value from the provider's metadata.
func NeedsGrounding(prompt, lane string, wsHasKnowledge bool) bool {
	if !wsHasKnowledge { return false }
	if len(strings.TrimSpace(prompt)) < GroundingMinLen { return false }
	return true
}
```

- [ ] **Step 2: `http_router.go` call site** (already calls `prov.Retrieve`; insert a `NeedsGrounding` gate that skips the call when false and omits the `grounding` key from the dispatched task).

- [ ] **Step 3: Tests** per spec §D6 acceptance: empty KB → false, short prompt → false, normal prompt with KB → true. Integration: a short-prompt run does not call the provider AND the `grounding` key is absent from the enqueued task.

- [ ] **Step 4: Commit**
```bash
git add internal/knowledge/grounding_gate.go internal/knowledge/grounding_gate_test.go internal/router/http_router.go
git commit -m "feat(knowledge): D6 relevance precheck for Step-0 grounding (no KB or short prompt → skip)"
```

---

## Task 4: D5 — Shared redaction primitive

**Files:**
- Create: `internal/redact/redact.go`
- Create: `internal/redact/redact_test.go`
- Modify: `internal/knowledge/redactor.go` (re-export `Blocked` for back-compat; deprecate the old `redactor.go` content)
- Modify: `internal/audit/middleware.go` (call `redact.Redact` before `Append`; FIRST fix the async-drop precondition)
- Modify: `node-daemon/interceptors/hook.mjs` (apply `Redact` to session summaries before they reach the Knowledge Plane)

- [ ] **Step 0: Precondition — fix audit async-drop first**
`internal/audit/middleware.go:55-57` currently uses `go func()` to
append, which discards the error and races the request ctx. Make
the append **synchronous** (or durably queued with surfaced errors)
before adding redaction on top.

- [ ] **Step 1: `internal/redact/redact.go`** (leaf pkg, imports nothing from AEGIS):

```go
package redact

import "regexp"

var (
	reEmail      = regexp.MustCompile(`...`)
	reIPv4       = regexp.MustCompile(`...`)
	// (lift the patterns from internal/knowledge/redactor.go)
)

func Blocked(body string) bool { /* same logic as before */ }

func Redact(body string) (string, int) { /* returns redacted + n */ }
```

- [ ] **Step 2: Update `internal/audit/middleware.go`** to call `redact.Redact` before `Append`. The redacted form is what the hash chain sees. VerifyChain still verifies because the rows stored ARE the redacted form.

- [ ] **Step 3: Tests** per spec §D5 acceptance: each pattern, 1000-run determinism, no-match passthrough, replacement count, integration asserting redaction in stored rows.

- [ ] **Step 4: Commit**
```bash
git add internal/redact/redact.go internal/redact/redact_test.go internal/knowledge/redactor.go internal/audit/middleware.go node-daemon/interceptors/hook.mjs
git commit -m "feat(redact): D5 shared redaction primitive (audit + session)"
```

---

## Task 5: D4 — Intervention-rate metric

**Files:**
- Create: `internal/metrics/interventions.go`
- Create: `internal/metrics/interventions_test.go`
- Modify: `cmd/gatewayd/main.go` (register the counter on the served `Registry`)
- Modify: `deploy/grafana/aegis-slo.json` (add intervention-rate panel)
- Modify: `deploy/prometheus/alerts.yaml` (add flag-gated `aegis_intervention_rate_high`)

- [ ] **Step 1: `interventions.go`** per spec §D4:

```go
package metrics

import "github.com/prometheus/client_golang/prometheus"

var Interventions = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "aegis_interventions_total",
		Help: "Human interventions, by workspace, lane and kind.",
	},
	[]string{"workspace_id", "lane", "kind"}, // kind ∈ {interrupt, correction, deny_tool, retry_failed}
)
```

- [ ] **Step 2: Register on the served `Registry`** (NOT `promauto`):
```go
// in cmd/gatewayd/main.go (where Registry is constructed)
reg.MustRegister(metrics.Interventions)
```

- [ ] **Step 3: F7 hook** increments the counter on every intervention event:
```js
// node-daemon/interceptors/hook.mjs
metrics.increment('interventions', { workspace_id, lane, kind: 'interrupt' });
```

- [ ] **Step 4: Tests** per spec §D4 acceptance: counter increments with the expected label set; a test asserting `run_id` is NOT a label (cardinality guard).

- [ ] **Step 5: Commit**
```bash
git add internal/metrics/interventions.go internal/metrics/interventions_test.go cmd/gatewayd/main.go node-daemon/interceptors/hook.mjs deploy/grafana/aegis-slo.json deploy/prometheus/alerts.yaml
git commit -m "feat(metrics): D4 intervention-rate counter (workspace_id, lane, kind)"
```

---

## Task 6: D3 — Role/tag capability scoping

**Files:**
- Create: `internal/capability/roles.go`
- Create: `internal/capability/roles_test.go`
- Modify: `internal/capability/types.go` (extend `Claims` with `Roles` + `Tags`)
- Modify: `internal/authz/intersect.go` (add required-role/tag check)
- Modify: `internal/auth/mock.go` (IssueWithFlags supports roles/tags)
- Modify: `admin-console/src/screens/Principals.tsx` (or new roles editor)

- [ ] **Step 1: `internal/capability/roles.go`** per spec §D3:

```go
package capability

// AttenuateStrings returns the child's list after verifying it is a
// subset of the parent's. An empty child list inherits the parent's.
// Any element absent from the parent is a hard error — without this,
// a child could mint itself a role the parent never held, which is
// privilege escalation straight through the D0 intersection.
func AttenuateStrings(parent, child []string) ([]string, error) { ... }
```

- [ ] **Step 2: Extend `Claims`** with `Roles []string` and `Tags []string` (JSON-tagged, omitempty).

- [ ] **Step 3: Wire `AttenuateStrings` into the existing F6 attenuation call site** (the same place `Scope` is attenuated).

- [ ] **Step 4: `internal/authz/intersect.go`** adds a required-role/tag check (403 if token lacks a required role/tag for the requested resource).

- [ ] **Step 5: `admin-console` roles/tags editor** (F5b extension).

- [ ] **Step 6: Tests** per spec §D3 acceptance: `AttenuateStrings` (subset ok, superset error, empty inherits); a child token cannot add a role the parent lacks; authz 403 when token lacks required role.

- [ ] **Step 7: Commit**
```bash
git add internal/capability/roles.go internal/capability/roles_test.go internal/capability/types.go internal/authz/intersect.go internal/authz/intersect_test.go internal/auth/mock.go admin-console/src/screens/Principals.tsx
git commit -m "feat(capability): D3 role/tag scoping (attenuating; subset invariant)"
```

---

## Task 7: D9 — Knowledge-base lifecycle management

**Files:**
- Create: `db/migrations/0010_knowledge_lifecycle.sql`
- Create: `internal/knowledge/maintenance/confidence.go`
- Create: `internal/knowledge/maintenance/lifecycle.go`
- Create: `internal/knowledge/maintenance/lifecycle_test.go`

- [ ] **Step 1: Migration** adds `confidence REAL`, `recalled_count INT`, `endorsed_count INT`, `last_recalled_at TIMESTAMPTZ` to `knowledge_records`, plus a partial index on `(confidence, recalled_count)` for prune scans.

- [ ] **Step 2: `confidence.go`** per spec §D9:

```go
package maintenance

func Confidence(recalled, endorsed int, lastRecalled time.Time, now time.Time) float64 {
	base := min(1.0, float64(recalled)*0.1 + float64(endorsed)*0.3)
	days := now.Sub(lastRecalled).Hours() / 24
	recency := max(0, 1 - days/180)
	ratio := 0.0
	if recalled > 0 { ratio = float64(endorsed) / float64(recalled) }
	return base*0.4 + recency*0.3 + ratio*0.3
}

func PruneCandidates(ctx context.Context, db *sql.DB, floor float64, unusedFor time.Duration) ([]int64, error)
func StaleEntries(ctx context.Context, db *sql.DB) ([]int64, error)
func PromotionCandidates(ctx context.Context, db *sql.DB) ([]int64, error)
```

- [ ] **Step 3: Scheduled maintenance pass** runs on the F9 scheduler, not on the request path. Writeback only when `|Δconfidence| > 0.05`.

- [ ] **Step 4: Re-ranking** by `similarity × confidence` in the retrieval path so the behavioural signal compensates for weak embeddings.

- [ ] **Step 5: Tests** per spec §D9 acceptance.

- [ ] **Step 6: Commit**
```bash
git add db/migrations/0010_knowledge_lifecycle.sql internal/knowledge/maintenance/
git commit -m "feat(knowledge): D9 KB lifecycle (confidence, prune, stale, promote)"
```

---

## Task 8: D2 — Codebase knowledge graph into Step-0 grounding

**Files:**
- Create: `internal/knowledge/codegraph.go`
- Create: `internal/knowledge/codegraph_test.go`
- Modify: `internal/knowledge/join.go` (add `JoinGroundingWithSources` next to the existing `JoinGrounding`)
- Modify: `internal/router/http_router.go` (resolve `CodeRef`s and call `JoinGroundingWithSources` when a provider is configured)

- [ ] **Step 1: `codegraph.go`** per spec §D2:

```go
package knowledge

type CodeRef struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind,omitempty"` // DEPENDS_ON | REFERENCES | IMPLEMENTS
}

type CodegraphProvider interface {
	Resolve(ctx context.Context, q RetrieveQuery) ([]CodeRef, error)
}

func JoinGroundingWithSources(snippets []Snippet, refs []CodeRef) string { ... }
```

- [ ] **Step 2: Noop provider** for dev (returns nil refs; `JoinGroundingWithSources` then omits the `Sources:` section).

- [ ] **Step 3: GitNexus adapter** (F12 thin shim over the existing index). Adapter is the only part that talks to GitNexus.

- [ ] **Step 4: `http_router.go` wiring** (no LaneCode literal yet — gate is `provider != nil && flag` until F8 maps Profile B → code lane).

- [ ] **Step 5: Tests** per spec §D2 acceptance: `JoinGroundingWithSources` appends `Sources:` only when refs are returned; escaping test for a path containing the fence terminator.

- [ ] **Step 6: Commit**
```bash
git add internal/knowledge/codegraph.go internal/knowledge/codegraph_test.go internal/knowledge/join.go internal/router/http_router.go
git commit -m "feat(knowledge): D2 codebase graph (CodeRef + JoinGroundingWithSources)"
```

---

## Task 9: D7 — Centralised interceptor policy (allowlist model)

**Files:**
- Create: `internal/router/interceptor_config.go`
- Create: `internal/router/interceptor_config_test.go`
- Create: `deploy/aegis_interceptors.yaml`
- Modify: `node-daemon/interceptors/registry.mjs` (verify hook ids against the allowlist; reject unknown; log and drop)
- Modify: `node-daemon/test-fixtures/no_org_names_in_core.sh` (extend to scan `aegis_interceptors.yaml` for shell metacharacters and `command:` key)

- [ ] **Step 1: `interceptor_config.go`** per spec §D7:

```go
package router

type InterceptorPolicy struct {
	Version int        `yaml:"version"`
	Hooks   []HookSpec `yaml:"hooks"`
}

type HookSpec struct {
	ID      string   `yaml:"id"`
	Event   string   `yaml:"event"` // PreToolUse | PostToolUse | RunEnd | ...
	Hook    string   `yaml:"hook"`  // vetted id, NEVER `command:`
	Args    []string `yaml:"args,omitempty"`
	Workspaces []string `yaml:"workspaces,omitempty"`
}

func LoadInterceptorPolicy(path string) (*InterceptorPolicy, error)
```

- [ ] **Step 2: `deploy/aegis_interceptors.yaml`** ships with the production hook set (no `command:` keys; vetted hook ids only).

- [ ] **Step 3: `registry.mjs` allowlist check** — unknown hook ids are logged and DROPPED, never executed. Args are passed via `execFile` argv, never via a shell.

- [ ] **Step 4: Policy signing** — HMAC-SHA256 over the policy body; the node verifies before applying. An unsigned policy is rejected.

- [ ] **Step 5: Distribution** via NATS `aegis.v1.<ws>.interceptor.policy` on connect and on change.

- [ ] **Step 6: S1 lint extension** — scan `aegis_interceptors.yaml` for shell metacharacters (`;`, `|`, `&`, ``, `$()`) and reject any `command:` key.

- [ ] **Step 7: Tests** per spec §D7 acceptance.

- [ ] **Step 8: Commit**
```bash
git add internal/router/interceptor_config.go internal/router/interceptor_config_test.go deploy/aegis_interceptors.yaml node-daemon/interceptors/registry.mjs
git commit -m "feat(interceptor): D7 centralised policy (allowlist, signed, no command: keys)"
```

---

## Task 10: D10 — Interceptor capability matrix as a test-enforced artifact

**Files:**
- Create: `docs/architecture/interceptor-matrix.md`
- Create: `tests/unit/gateway/interceptor_matrix_test.go`

- [ ] **Step 1: `interceptor-matrix.md`** — engines × capabilities (wrapper, proxy, hook, context-append, cancel), each cell `✓` / `—` / `partial` with a footnote.

- [ ] **Step 2: `interceptor_matrix_test.go`** — for each `✓` cell, assert the corresponding strategy is registered in the factory. For each `—` cell, assert no strategy is registered. Adding an engine without updating the matrix fails CI.

- [ ] **Step 3: Test** (manually verified) that editing the matrix to disagree with the factory causes the test to fail.

- [ ] **Step 4: Commit**
```bash
git add docs/architecture/interceptor-matrix.md tests/unit/gateway/interceptor_matrix_test.go
git commit -m "test(interceptor): D10 capability matrix as test-enforced artifact"
```

---

## Task 11: Final verification + tag

- [ ] **Step 1: Full sweep**
```bash
go test -race -count=1 ./... 2>&1 | grep -E "FAIL|ok" | tail -16
```
Expected: 16 packages green (one more if F12 adds a new package — likely no).

- [ ] **Step 2: T9 lint**
```bash
grep -rEn "cuongtranhung|github.com/cuongtranhung|aegis-company" internal/redact/ internal/knowledge/{friction,gap,grounding_gate,codegraph}.go internal/knowledge/maintenance/ internal/metrics/interventions.go internal/capability/roles.go internal/router/interceptor_config.go docs/architecture/interceptor-matrix.md deploy/aegis_interceptors.yaml node-daemon/interceptors/registry.mjs 2>&1
echo "(empty=clean)"
```

- [ ] **Step 3: Tag**
```bash
git tag -a v0.1.0-f12-teamai-learnings -m "Phase F12 complete: TeamAI-inspired improvements (ADR-0003).
Ten techniques per ADR-0003:
  D1 friction-based knowledge capture (internal/knowledge/friction.go)
  D2 codebase graph (CodeRef + JoinGroundingWithSources)
  D3 role/tag capability scoping (internal/capability/roles.go)
  D4 intervention-rate metric (internal/metrics/interventions.go)
  D5 shared redaction primitive (internal/redact/, audit + session)
  D6 relevance precheck (internal/knowledge/grounding_gate.go)
  D7 centralised interceptor policy (allowlist, signed, no command: keys)
  D8 knowledge-gap feedback loop (GapSignal in guard.go)
  D9 KB lifecycle (db/migrations/0010, maintenance/confidence.go)
  D10 interceptor capability matrix as test-enforced artifact
10 task commits on top of v0.1.0-p1-data-integrity.
T9 lint clean; 16/16 packages green under -race."
```

---

## Open Items (carried from the design supplement)

- **D2 profile/lane gate** — `LaneCode` does not exist. Until F8 maps Profile B → code lane, the gate is `provider != nil && config_flag`, not a lane literal. (F12.1+.)
- **D2 backend choice** — reuse GitNexus (default, no new native toolchain) vs. tree-sitter. (F12.1+.)
- **D4 alert threshold** — ship metric + panel first; alert behind a flag until a baseline exists.
- **D5 retention policy** — redaction is lossy. If an investigation ever requires original payloads, a separate sealed store (not the ledger) is the answer. (F12.1+.)
- **D9 embedder** — D9 is useful while `HashEmbedder` is a mock but does not replace shipping a real embedder. Track separately.

---

*End of F12 plan.*
