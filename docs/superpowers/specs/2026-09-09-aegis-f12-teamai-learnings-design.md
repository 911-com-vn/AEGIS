# AEGIS Phase F12 — TeamAI-Inspired Improvements Design Supplement

**Date:** 2026-09-09
**Phase:** F12 (Cross-cutting learnings from Tencent/teamai-cli, 2–3 weeks L1+L2)
**Status:** Draft for Review
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §10 (MCP), §14 (interceptors), §18 (auto-compounding), §19 (redactor + decay), §22 (observability)
**Main spec:** [`2026-09-06-aegis-implementation-spec.md`](2026-09-06-aegis-implementation-spec.md) §F6, §F7, §F10, §F11
**Source of inspiration:** [Tencent/teamai-cli](https://github.com/Tencent/teamai-cli) — "Make Every Team AI Native" (TypeScript CLI, MIT)

---

## Purpose

This document records the design decisions for adopting ten techniques
from Tencent's **TeamAI-CLI** into AEGIS. TeamAI is a team-collaboration
tool that distributes skills/rules/MCP across 10+ AI agents and captures
team knowledge from session friction. AEGIS is an enterprise agent
orchestration & governance platform. The two are complementary: TeamAI
optimizes for *signal* (friction), *distribution* (roles/tags), and
*improvement* (digest/dashboard); AEGIS optimizes for *governance*,
*dispatch*, and *audit*.

Each decision is scoped to a concrete AEGIS component with an interface,
a formula, and acceptance criteria.

> **Guiding principle:** adopt TeamAI's *signal-driven* mindset — capture
> knowledge only on friction, retrieve grounding only when relevant,
> measure intervention rate — while preserving AEGIS's governance
> invariants (N1–N6, S1–S12).

> **Anti-principle:** TeamAI's distribution model ships free-form shell
> commands from a shared repo to every member's machine, gated only by
> code review. AEGIS must NOT reproduce this (see D7). Where TeamAI
> trades isolation for convenience, AEGIS keeps isolation.

---

## Preconditions

F12 extends components that carry known open defects from the
F0–F11 review (2026-09-09). Two are load-bearing for this phase:

| Precondition | Status | Blocks |
|---|---|---|
| Audit chain fork fixed (`BeginTx` + `pg_advisory_xact_lock`) | ✅ done — `internal/audit/postgres.go:40-51`, tag `v0.1.0-p1-data-integrity` | D5 |
| Audit append is **still fire-and-forget with a swallowed error and a request-scoped ctx** — `internal/audit/middleware.go:55-57` | ❌ open | **D5** |
| Auth + audit middleware ordering | ✅ fixed, tag `v0.1.0-p0-security-fixes` | D5, D6 |

**D5 MUST NOT ship before the async-drop path is fixed.** Adding
redaction on top of a write path that can silently drop events makes it
impossible to prove redaction ran — the acceptance test would pass while
production loses rows.

---

## Locked Decisions

### D1. Friction-based knowledge capture (arch §18, spec §F10)

> **Update 2026-12-29:** the friction gate (`FrictionScore`, `GapAdjustment`, `ShouldCapture`) was removed; see [the learning stores](2026-12-29-aegis-learning-stores.md).

**What TeamAI does:** its Stop hook scores a session by *friction* —
interruptions, corrections, denied tool calls, failed-tool retries — and
only suggests sharing a learning when the score is high. A long but
smooth session does not trigger. Crucially, scale signals (tool count,
tool diversity) are capped so they can *never* fire on their own.

**What AEGIS has now:** `internal/knowledge/auto_compound.go`
`ShouldAutoCompound(Fact)` compounds when (a) `WorkspaceHits >= 3`,
(b) `Confidence >= 0.8`, (c) `AgeDays <= 7`. This is *volume-based*, not
*signal-based* — it can compound noise.

**Design:** add a friction signal to the capture path. See **D8** for the
knowledge-gap term that completes the loop.

- New file `internal/knowledge/friction.go`:

```go
package knowledge

// FrictionSignal is a per-run accumulation of human-intervention events.
type FrictionSignal struct {
	Interruptions int // human interrupted the run
	Corrections   int // human re-prompted to course-correct
	DeniedTools   int // human denied a tool call
	FailedRetries int // agent retried a failing tool
}

// Weights for the primary friction signals. Each sits deliberately BELOW
// the default threshold on its own: one stray Ctrl-C must not trigger
// capture, but two independent signals should.
const (
	weightInterruption = 0.25
	weightCorrection   = 0.20
	weightDeniedTool   = 0.30
	frictionCap        = 2.0
)

// retryPoints maps failed-tool retries onto a gradient rather than a
// linear weight: retrying a flaky tool two or three times is routine
// noise, while a long retry storm is a real signal. Mirrors TeamAI's
// CONTRIBUTE_TOOLERROR_TIERS.
func retryPoints(n int) float64 {
	switch {
	case n >= 10:
		return 0.50
	case n >= 5:
		return 0.30
	case n >= 3:
		return 0.15
	default:
		return 0
	}
}

// FrictionScore returns a capped-but-not-normalised score. It is
// deliberately NOT squashed into [0,1]: saturating at 1.0 would make
// "hit one snag" and "fought this all afternoon" indistinguishable,
// which is precisely the discrimination auto-compound needs.
func FrictionScore(s FrictionSignal) float64 {
	total := float64(s.Interruptions)*weightInterruption +
		float64(s.Corrections)*weightCorrection +
		float64(s.DeniedTools)*weightDeniedTool +
		retryPoints(s.FailedRetries)
	if total > frictionCap {
		total = frictionCap
	}
	return total
}

// ShouldCapture gates auto-compound on friction plus the D8 knowledge-gap
// adjustment. Default threshold 0.4 (AEGIS_KNOWLEDGE_FRICTION_THRESHOLD).
func ShouldCapture(s FrictionSignal, g GapSignal, threshold float64) bool {
	return FrictionScore(s)+GapAdjustment(g) >= threshold
}
```

Calibration at the default threshold of `0.4`:

| Scenario | Score | Captures? |
|---|---|---|
| 1 interruption | 0.25 | no |
| 2 interruptions | 0.50 | yes |
| 1 denied tool | 0.30 | no |
| 1 denied tool + 1 correction | 0.50 | yes |
| 3 failed retries, nothing else | 0.15 | no |
| 10 failed retries | 0.50 | yes |

- **Wiring:** the F7 interceptor and the node daemon's event buffer
  already observe tool calls and run lifecycle. Add a `friction`
  accumulator per `run_id`; on run end, publish
  `aegis.v1.<ws>.run.friction` carrying the `FrictionSignal`. The
  Knowledge Plane consumes it and calls `ShouldCapture` before
  auto-compounding.
- **Dedup:** each `run_id` is evaluated **at most once** (TeamAI's
  `hinted` flag). The consumer keeps an evaluated-set keyed by `run_id`
  with the same TTL as the idempotency store.
- **Config:** `AEGIS_KNOWLEDGE_FRICTION_THRESHOLD` (default `0.4`).

**Acceptance:** unit tests for `FrictionScore` (per-weight, tier
boundaries at n=2/3/5/10, cap) and `ShouldCapture` (threshold boundary,
each row of the calibration table); integration test asserting a smooth
run (0 friction) does NOT compound while a high-friction run does; test
that a repeated `run.friction` event for the same `run_id` is ignored.

---

### D2. Codebase knowledge graph into Step-0 grounding (arch §17, spec §F10)

**What TeamAI does:** builds a codebase graph with typed edges
(`DEPENDS_ON`, `REFERENCES`, `IMPLEMENTS`) via a tree-sitter AST parser
(WASM, no native toolchain), with a regex heuristic track as fallback.
Recall hits return a `Sources:` line with exact file paths, so the agent
starts from the right file instead of re-exploring the repo.

**What AEGIS has now:** `internal/knowledge/join.go` `JoinGrounding([]Snippet) string`
returns a grounding block from pgvector retrieval. AEGIS also integrates
GitNexus (codegraph) as a separate tool, but the grounding dossier does
not surface precise source references.

**Design:** extend the grounding dossier with a codebase-graph slice.

- New file `internal/knowledge/codegraph.go`:

```go
package knowledge

import "context"

// CodeRef is one precise source reference for a grounding hit.
type CodeRef struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind,omitempty"` // DEPENDS_ON | REFERENCES | IMPLEMENTS
}

// CodegraphProvider resolves a query to precise source references.
// Implemented by a GitNexus-backed adapter and a Noop for dev.
type CodegraphProvider interface {
	Resolve(ctx context.Context, q RetrieveQuery) ([]CodeRef, error)
}

// JoinGroundingWithSources extends JoinGrounding with a `Sources:`
// section. Kept as a separate function so the existing JoinGrounding
// contract (and its callers) are unchanged.
func JoinGroundingWithSources(snippets []Snippet, refs []CodeRef) string
```

- **Wiring:** `internal/router/http_router.go` resolves refs only when a
  `CodegraphProvider` is configured AND the run is a code-oriented
  profile. It passes the resolved refs into `JoinGroundingWithSources`.
- **Backend:** reuse the existing GitNexus index via a thin adapter; do
  NOT ship a second tree-sitter parser. If GitNexus is unavailable the
  provider degrades to Noop (N3 fail-open for auxiliary).
- **Untrusted content (S8):** `CodeRef.Path` values are data, not
  instructions. They are emitted inside the same untrusted-content fence
  as the rest of the dossier, and path strings are escaped so a crafted
  path cannot break out of the fence (see D9).

> **Open item — profile/lane gate.** The lane constants are
> `LaneFast` / `LaneOps` / `LaneSlow` (`internal/router/lane_classifier.go:14-16`).
> There is **no `LaneCode`**. The Profile B (F8, SDLC) → lane mapping must
> be confirmed at implementation time; until then the gate is the
> provider being non-nil plus an explicit config flag, not a lane literal.

**Acceptance:** unit test for `JoinGroundingWithSources` appending a
`Sources:` section when refs are returned and omitting it when empty;
escaping test for a path containing the fence terminator; integration
test with a real GitNexus index (skipped when `AEGIS_TEST_GITNEXUS` unset).

---

### D3. Role/tag capability scoping (arch §4, spec §F4/F6)

**What TeamAI does:** `teamai roles` maps role → namespace so each member
syncs only the skills for their role; `teamai tags` lets members
subscribe to just the tags they need. This reduces load and attack surface.

**What AEGIS has now:** the capability JWT carries `flags`;
`internal/authz/intersect.go` intersects claimed flags with the
principal's current flags (F6 D4). Capability scope is not organised by
role/tag.

**Design:** add role/tag to the capability model **as attenuating fields**.

- Extend `internal/capability/types.go` `Claims`:

```go
Roles []string `json:"roles,omitempty"` // e.g. ["data-engineer"]
Tags  []string `json:"tags,omitempty"`  // e.g. ["reporting","etl"]
```

- **Attenuation invariant (S9) — non-negotiable.** Roles and tags
  attenuate exactly like `Scope`: a child token may only *narrow* them.

```go
// AttenuateStrings returns the child's list after verifying it is a
// subset of the parent's. An empty child list inherits the parent's.
// Any element absent from the parent is a hard error — without this,
// a child could mint itself a role the parent never held, which is
// privilege escalation straight through the D0 intersection.
func AttenuateStrings(parent, child []string) ([]string, error)
```

  Enforced in the same place as scope attenuation (F6 D1/D2/D3, commit
  `49298fa`), not in a separate code path.
- **Enforcement:** `internal/authz/intersect.go` additionally checks that
  the requested resource's required role/tag is present in the token;
  absent → 403.
- **Distribution:** the Admin Console (F5b) gains a roles/tags editor.

**Acceptance:** unit tests for `AttenuateStrings` (subset ok, superset
error, empty inherits, duplicate handling); **an attenuation test
asserting a child token cannot add a role the parent lacks**; authz test
asserting 403 when the token lacks the required role/tag.

---

### D4. Intervention-rate metric in observability (arch §22, spec §F11)

**What TeamAI does:** `teamai digest` reports token usage, conversation
volume, and **intervention rate**; `teamai dashboard` shows live session
status and intervention count. Intervention rate is a quality signal.

**What AEGIS has now:** F11 ships Prometheus alerts + a Grafana SLO
dashboard but does not measure how often a human intervenes in a run.

**Design:** add an intervention counter, following the existing
`internal/metrics/prometheus.go` house style (explicit construction into
the `Registry` struct — **not** `promauto`, which registers into the
default registry that `cmd/gatewayd` already serves separately).

- Extend `internal/metrics.Registry`:

```go
// Interventions counts human interventions, by workspace, lane and kind.
//
// run_id is deliberately NOT a label: it is unbounded, so one label value
// per run would create one never-reclaimed time series per run and take
// Prometheus down at AEGIS's stated scale. Per-run detail belongs in the
// audit ledger; Prometheus carries only aggregatable dimensions.
Interventions *prometheus.CounterVec
```

```go
Interventions: prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "aegis_interventions_total",
		Help: "Human interventions, by workspace, lane and kind.",
	},
	[]string{"workspace_id", "lane", "kind"}, // kind ∈ {interrupt, correction, deny_tool, retry_failed}
),
```

- **Wiring:** the same F7 interceptor that feeds D1's friction signal
  increments the counter, and it must be registered on the `Registry`
  that `cmd/gatewayd` actually serves.
- **Dashboard:** F11 Grafana gains an "Intervention rate" panel:
  `sum(rate(aegis_interventions_total[1h])) by (lane)`.
- **Alert (deferred):** `aegis_intervention_rate_high` behind a config
  flag until a baseline exists.

> **Cardinality note.** `workspace_id` is bounded by tenant count and is
> acceptable today. If workspace count grows beyond ~10k, drop it to
> `lane` + `kind` and keep per-workspace attribution in the ledger.

**Acceptance:** unit test that the interceptor increments the counter
with the expected label set; **a test asserting `run_id` is not a label**;
test that the counter is registered on the served registry; Grafana JSON
panel present; alert YAML rule present but flag-gated.

---

### D5. Shared redaction primitive for audit + session summaries (arch §19, spec §F3/F10)

**What TeamAI does:** applies one redaction helper (`redactWithEnv`)
consistently at *every* boundary — before caching, logging, or displaying
anything user-controlled.

**What AEGIS has now — corrected:** `internal/knowledge/redactor.go`
exports exactly one function:

```go
func Blocked(body string) bool
```

This is a **predicate that refuses to persist** a payload, not a
transform that redacts one. There is **no `knowledge.Redact`**. The
regex set (`reEmail`, `reIPv4`, `reIPv6`, `reSSN`, `reCard`, `reAWSKey`,
`reSecret`, `reJWT`, `reBearerTok`) is good and reusable, but the
redaction transform must be **written**, not merely re-wired. This is
real scope, not a one-line adapter.

**Design:** extract a shared leaf package; do not make audit depend on
the Knowledge Plane.

- New package `internal/redact` (leaf — imports nothing from AEGIS):

```go
package redact

// Blocked reports whether body contains any arch §19.1 pattern.
// Moved here from internal/knowledge/redactor.go; knowledge re-exports
// it for backwards compatibility.
func Blocked(body string) bool

// Redact replaces every §19.1 match with a stable placeholder and
// returns the redacted text plus the number of replacements.
//
// Redact MUST be deterministic: identical input yields byte-identical
// output. The audit hash chain is computed over the redacted form, so
// any nondeterminism here silently breaks chain verification.
func Redact(body string) (string, int)
```

- **Layering:** `internal/audit` imports `internal/redact`, **not**
  `internal/knowledge`. Audit is a foundational service (F3); the
  Knowledge Plane is a higher tier (F10). The original wiring inverted
  this dependency.
- **Hash-chain ordering invariant.** Redaction runs **before**
  `HashChain` computes, and **never again** on replay. Verification
  recomputes the chain over stored (already-redacted) rows. Violating
  either half breaks WORM verification.
- **Lossiness is a policy decision, recorded here:** once redacted, the
  ledger can no longer reproduce the original payload for an
  investigation. Accepted — N5 requires that an action be *attributable*,
  not that its payload be retained verbatim.
- **Wiring:** `internal/audit/middleware.go` redacts the payload before
  `Append`. The node daemon applies the same function to session
  summaries before they reach the Knowledge Plane.
- **Blocked on the Precondition above:** the async fire-and-forget append
  at `internal/audit/middleware.go:55-57` must become synchronous (or
  durably queued with surfaced errors) first.

**Acceptance:** unit tests for `Redact` (each pattern, determinism across
1000 runs, no-match passthrough, replacement count); integration test
asserting a JWT / Bearer token / email in an audit payload is redacted in
the stored row; **chain test asserting `Replay` + recompute still
verifies after redaction**; test asserting `internal/audit` does not
import `internal/knowledge`.

---

### D6. Relevance precheck for Step-0 grounding (arch §17, spec §F10)

**What TeamAI does:** its recall subagent runs a *relevance precheck*
(`teamai recall --check`) and skips retrieval entirely when the task is
unrelated to team knowledge.

**What AEGIS has now:** Step-0 grounding retrieves for every run, spending
the 150 ms / 400 ms deadline even on runs that need no grounding.

**Design:** add a cheap, conservative relevance gate.

- Extend `internal/knowledge/guard.go`:

```go
// NeedsGrounding decides whether a run should pay for Step-0 retrieval.
//
// lane is the STRING form of router.Lane ("fast" | "ops" | "slow").
// It is not the router.Lane type: internal/router already imports
// internal/knowledge, so taking that type here would close an import
// cycle (knowledge → router → knowledge).
//
// The gate is deliberately conservative — it skips only when retrieval
// is confidently pointless, and grounds whenever in doubt. Precedent:
// the F2 lane classifier was rendered inert by over-tuned static keyword
// scoring; this gate must not repeat that failure mode, so an empty
// knowledge base and a trivially short prompt are the only hard skips.
func NeedsGrounding(prompt, lane string, wsHasKnowledge bool) bool {
	if !wsHasKnowledge {
		return false // nothing to retrieve — skip unconditionally
	}
	if len(strings.TrimSpace(prompt)) < groundingMinLen {
		return false
	}
	return true
}
```

- **`wsHasKnowledge`** is a cached per-workspace boolean (does this
  workspace have any knowledge records at all?), refreshed on ingest.
  This is the highest-precision, lowest-cost signal available and it
  requires no keyword list.
- **Future refinement (not in F12):** D8's recall-quality history makes it
  possible to learn which prompt shapes historically produced hits. That
  is a better long-term gate than any static heuristic — deferred until
  the D8 data exists.
- **Wiring:** `internal/router/http_router.go` (POST /runs) calls
  `NeedsGrounding` before `prov.Retrieve`. When false, skip retrieval and
  omit the `grounding` context key — reusing the existing
  `delete(ctxMap, "grounding")` path so a client cannot supply its own.
- **Config:** `AEGIS_KNOWLEDGE_GROUNDING_MIN_LEN` (default `40`).

**Acceptance:** unit tests for `NeedsGrounding` (empty KB → false, short
prompt → false, normal prompt with KB → true); integration test asserting
a short-prompt run does not call the provider **and** that the
`grounding` key is absent from the enqueued task.

---

### D7. Centralised interceptor policy — allowlist model (arch §14, spec §F7)

**What TeamAI does:** declares hooks once in `hooks/hooks.yaml`
(`command: 'bash -lc "..."'`) and `teamai pull` delivers them to every
member's machine, where they execute on `SessionStart` / `PreToolUse`.
The only gate is Merge Request review.

**Why AEGIS must NOT copy this directly.** Distributing a free-form
`command` string from the gateway to every node turns the gateway into a
**remote-code-execution distribution channel targeting node hosts**. For
a platform whose entire premise is that agent work runs inside
`--cap-drop=ALL --read-only --user 10001` containers (arch §11.2, S1),
shipping arbitrary shell to the host is a direct contradiction of the
threat model. TeamAI can accept this trade; AEGIS cannot.

**What AEGIS has now:** F7 interceptors are configured per-node; there is
no single source of truth for interceptor policy.

**Design:** centralise the policy, but distribute **references to vetted
interceptors**, never executable strings.

- New file `internal/router/interceptor_config.go`:

```go
// InterceptorPolicy is the single source of truth for interceptor
// configuration, loaded from aegis_interceptors.yaml.
type InterceptorPolicy struct {
	Version int        `yaml:"version"`
	Hooks   []HookSpec `yaml:"hooks"`
}

type HookSpec struct {
	ID      string `yaml:"id"`
	Event   string `yaml:"event"` // PreToolUse | PostToolUse | RunEnd | ...
	Matcher string `yaml:"matcher,omitempty"`

	// Hook names a vetted interceptor that is ALREADY INSTALLED in the
	// worker image. It is an identifier, not a command line: the gateway
	// must never be able to make a node execute code it does not already
	// ship. Unknown ids are rejected by the node, not run.
	Hook string   `yaml:"hook"`
	Args []string `yaml:"args,omitempty"`

	Workspaces []string `yaml:"workspaces,omitempty"`
}
```

- **Allowlist:** the set of valid `Hook` ids is compiled into the worker
  image (`node-daemon/interceptors/registry.mjs`). A node receiving an
  unrecognised id logs and **drops** that hook; it never falls back to
  shell.
- **Args are data, not code:** passed as an `execFile` argv vector, never
  through a shell. No `bash -lc`, no string interpolation.
- **Execution locus:** hooks run inside the run's sandbox, under the same
  cgroup/capability restrictions as the agent — not on the node host.
- **Signing:** the policy is signed by the gateway; nodes verify before
  applying. An unsigned or badly-signed policy is rejected.
- **Ownership + clean removal (TeamAI's reconcile pattern, kept):** every
  applied hook carries an `aegis:` ownership marker so reconciliation
  never clobbers node-local configuration, and a policy version with a
  hook removed causes the node to remove exactly the hooks it owns.
- **Distribution:** gateway → nodes over NATS
  `aegis.v1.<ws>.interceptor.policy` on connect and on change.
- **Lint:** extend `tests/lint/no_dangerous_flags.sh` (S1) to scan
  `aegis_interceptors.yaml` for shell metacharacters and for any attempt
  to reintroduce a `command:` key.
- **Config:** `AEGIS_INTERCEPTOR_CONFIG` (default `aegis_interceptors.yaml`).

**Acceptance:** unit test for YAML parse + validation; **test asserting a
`command:` key is rejected by the schema**; test asserting an unknown
`Hook` id is dropped rather than executed; test asserting an unsigned
policy is rejected; test asserting args containing shell metacharacters
are passed through literally as argv and not interpreted; integration
test asserting a node applies a policy and removes an owned hook when the
policy drops it; S1 lint extended and green.

---

### D8. Knowledge-gap feedback loop (arch §17/§18, spec §F10)

**What TeamAI does:** every recall records `hitCount`, `missCount`, and
`topScore` for the session (`recall-quality.ts`). At capture time
(`applyPhase2Adjustments`) those become score adjustments: all-miss adds
a bonus and flags `isKnowledgeGap`; a hit with a weak top score adds a
smaller bonus; a session that *succeeded* while recall hit is
down-weighted, because nothing new was learned.

This is what makes the loop **self-closing**: retrieval failure
automatically becomes the signal to create knowledge. Without it, D1
measures friction but the system still cannot learn *where its knowledge
base is thin*.

**What AEGIS has now:** `Guarded.Retrieve` returns `nil, nil` on
failure (correct fail-open, N3) and **records nothing**. There is no way
to know which workspaces or query shapes the KB is failing.

**Design:** record retrieval quality, feed it into D1's capture gate.

- Extend `internal/knowledge/guard.go` — `Guarded.Retrieve` records a
  per-run quality sample on every call (best-effort; never blocks or
  fails the retrieve path, matching TeamAI's discipline):

```go
// GapSignal is the per-run accumulation of retrieval quality.
type GapSignal struct {
	Hits      int     // retrievals that returned ≥1 snippet
	Misses    int     // retrievals that returned none
	TopScore  float64 // best match score seen this run
	Succeeded bool    // run finished with no human intervention
}

const (
	gapAllMissBonus      = 0.35
	gapLowScoreBonus     = 0.15
	gapLowScoreCutoff    = 0.45
	gapSuccessDownweight = 0.20
)

// GapAdjustment converts retrieval quality into a capture-score delta.
func GapAdjustment(g GapSignal) float64 {
	if g.Hits+g.Misses == 0 {
		return 0 // no retrieval attempted — no signal either way
	}
	adj := 0.0
	switch {
	case g.Hits == 0:
		adj += gapAllMissBonus // the KB has a hole here
	case g.TopScore < gapLowScoreCutoff:
		adj += gapLowScoreBonus // it had something, but weak
	}
	if g.Succeeded && g.Hits > 0 {
		adj -= gapSuccessDownweight // solved using existing knowledge
	}
	return adj
}
```

- **`Succeeded`** is AEGIS's analogue of TeamAI's git-commit heuristic,
  and a stronger one: run completed, no interruption, no approval
  escalation.
- **Wiring:** the quality sample rides the same
  `aegis.v1.<ws>.run.friction` event as D1; `ShouldCapture` consumes both.
- **Observability:** export recall hit-rate as a metric alongside D4 —
  `aegis_knowledge_recall_total{workspace_id,result}` with
  `result ∈ {hit, miss}`. Recall hit-rate is currently absent from the
  §1.4 metric set and is the single best measure of whether the Knowledge
  Plane is earning its cost.

**Acceptance:** unit tests for `GapAdjustment` (no-retrieval → 0,
all-miss → bonus, weak-hit → smaller bonus, success+hit → downweight,
combined); test that recording never affects `Retrieve`'s return value or
latency budget; integration test asserting an all-miss run crosses the
capture threshold that the same run without the gap signal would not.

---

### D9. Knowledge-base lifecycle management (arch §18/§19, spec §F10)

**What TeamAI does:** `src/maintenance/` implements a full KB lifecycle —
confidence scoring with writeback, prune candidates, hot/cold annotation,
stale-entry detection with update drafts, and promotion of
high-confidence learnings to formal knowledge. Confidence is:

```
base       = min(1.0, recalled×0.1 + upvoted×0.3)
recency    = max(0, 1 − daysSinceLastRecall/180)
ratio      = upvoted / max(1, recalled)
confidence = base×0.4 + recency×0.3 + ratio×0.3
```

with writeback only when the delta exceeds 0.05 (avoiding write
amplification), and the resulting confidence feeding re-ranking.

**What AEGIS has now:** `internal/knowledge/decay.go` (a decay function)
and `auto_compound.go` (an entry gate). There is **no prune, no
promotion, no staleness detection, and no hotness signal**. A knowledge
plane with ingest and decay but no lifecycle accumulates indefinitely.

**Why this matters beyond tidiness — it is a hedge.** `internal/knowledge/embed.go`
`HashEmbedder` produces effectively random cosine distances, so vector
ranking is currently meaningless. Confidence, recency and hotness are
**behavioural** signals that rank correctly *regardless of embedding
quality*. Shipping D9 makes retrieval useful before a real embedder
lands, and keeps it useful if the embedder ever regresses.

**Design:** new sub-package `internal/knowledge/maintenance/`.

```go
// Confidence combines usage, recency and endorsement into [0,1].
// Recorded as a column on knowledge_records — NOT written back into
// document frontmatter (TeamAI's approach), which would cause git churn
// and is unnecessary when a real database is available.
func Confidence(recalled, endorsed int, lastRecalled time.Time, now time.Time) float64

// PruneCandidates returns records below the confidence floor and unused
// for longer than the retention window. Returns candidates only —
// deletion is a separate, audited operation.
func PruneCandidates(ctx context.Context, db *sql.DB, floor float64, unusedFor time.Duration) ([]RecordID, error)

// StaleEntries returns records whose source has changed since ingest.
func StaleEntries(ctx context.Context, db *sql.DB) ([]RecordID, error)

// PromotionCandidates returns learnings whose confidence and breadth
// justify promotion to formal knowledge. Reuses ShouldAutoCompound's
// thresholds so there is one definition of "established".
func PromotionCandidates(ctx context.Context, db *sql.DB) ([]RecordID, error)
```

- **Migration:** `db/migrations/00NN_knowledge_lifecycle.sql` adds
  `confidence`, `recalled_count`, `endorsed_count`, `last_recalled_at`
  to `knowledge_records`, plus an index supporting the prune scan (a full
  table scan here would be a real cost at scale).
- **Scheduled job:** a maintenance pass runs on the F9 scheduler, not on
  the request path. Writeback only when `|Δconfidence| > 0.05`.
- **Ranking:** retrieval re-ranks by `similarity × confidence`, so the
  behavioural signal compensates for weak embeddings.
- **Pruning is audited:** every prune writes an audit row (N5). Knowledge
  deletion is an action, not a maintenance detail.

**Acceptance:** unit tests for `Confidence` (each term, the 180-day
recency floor, boundary values); test that writeback is skipped below the
0.05 delta; test that `PruneCandidates` returns candidates without
deleting; test asserting a prune emits an audit row; ranking test
asserting a high-confidence record outranks a low-confidence one at equal
similarity.

---

### D10. Interceptor capability matrix as a test-enforced artifact (arch §14, spec §F7)

**What TeamAI does:** publishes a capability matrix — 13 capabilities ×
10 agent harnesses, with explicit `—` for unsupported combinations. The
matrix is the contract, and it is visible.

**What AEGIS has now:** F7 (`v0.1.0-f7-interceptors`) supports multiple
engines through an engine→strategy factory, but there is no published
matrix. The F0–F11 review found the proxy interceptor is HTTP-only —
a limitation nothing in the docs discloses.

**Design:** make the matrix a checked-in artifact with a test that fails
when reality and the matrix disagree.

- `docs/architecture/interceptor-matrix.md` — engines × capabilities
  (wrapper, proxy, hook, context-append, cancel), each cell `✓` / `—` /
  `partial` with a footnote.
- `tests/unit/gateway/interceptor_matrix_test.go` asserts every `✓` cell
  corresponds to a registered strategy in the factory, and every `—`
  cell has none. Adding an engine without updating the matrix fails CI.

**Acceptance:** matrix file present; test present and green; test proven
to fail when a matrix cell is edited to disagree with the factory.

---

## Task Decomposition

1. **Pre-flight** — verify F0–F11 green; confirm the audit async-drop fix
   (Preconditions table) has landed before starting D5.
2. **D1** — `internal/knowledge/friction.go` + F7 interceptor wiring +
   `aegis.v1.<ws>.run.friction` event + dedup set + tests.
3. **D8** — recall-quality recording in `guard.go` + `GapAdjustment` +
   `ShouldCapture` integration + recall hit-rate metric + tests.
   *(Do D8 with D1 — they share the event and the gate.)*
4. **D5** — extract `internal/redact` + write the `Redact` transform +
   audit middleware wiring + node daemon session redaction + chain tests.
5. **D6** — `NeedsGrounding` + `wsHasKnowledge` cache + router wiring + tests.
6. **D4** — intervention counter on the served `Registry` + Grafana panel
   + flag-gated alert + tests.
7. **D3** — capability roles/tags + `AttenuateStrings` + `intersect.go`
   enforcement + Admin Console editor + attenuation tests.
8. **D9** — `internal/knowledge/maintenance/` + migration + scheduled job
   + confidence re-ranking + tests.
9. **D2** — `codegraph.go` + GitNexus adapter + `JoinGroundingWithSources`
   + escaping + tests.
10. **D7** — `interceptor_config.go` (allowlist model) + policy signing +
    NATS distribution + ownership markers + S1 lint extension + tests.
11. **D10** — interceptor matrix + enforcement test.
12. **Final verification** + tag `v0.1.0-f12-teamai-learnings`.

## Open Items

- **D2 profile/lane gate:** `LaneCode` does not exist; the Profile B (F8)
  → lane mapping must be confirmed. Until then the gate is
  provider-non-nil + config flag.
- **D2 backend choice:** reuse GitNexus (default, no new native
  toolchain) vs. a lightweight tree-sitter adapter.
- **D4 alert threshold:** needs a usage baseline; ship metric + panel
  first, alert behind a flag.
- **D9 embedder:** D9 is designed to be useful while `HashEmbedder`
  remains a mock, but it does not replace shipping a real embedder.
  Track that separately.
- **D5 retention policy:** redaction is lossy. If an investigation ever
  requires original payloads, a separate sealed store — not the ledger —
  is the answer. Out of scope for F12.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. This document records
F12-scoped additions that extend existing F3/F6/F7/F10/F11 components.

## Cross-References

- Arch doc: §4 (two-tier authz), §11.2 (container flags), §14
  (interceptors), §17 (Step 0), §18 (auto-compounding), §19 (redactor +
  decay), §22 (observability)
- Main spec: §F6 (budget/cycle), §F7 (interceptors), §F10 (knowledge),
  §F11 (observability)
- Existing files: `internal/knowledge/{auto_compound,decay,guard,join,redactor,embed}.go`,
  `internal/capability/types.go`, `internal/authz/intersect.go`,
  `internal/audit/{middleware,postgres}.go`, `internal/metrics/prometheus.go`,
  `internal/router/{http_router,lane_classifier}.go`
- Review: F0–F11 phase review, 2026-09-09 (Preconditions table)
- Source: [Tencent/teamai-cli](https://github.com/Tencent/teamai-cli)

---

*End of F12 supplement. Hand off to writing-plans skill.*
