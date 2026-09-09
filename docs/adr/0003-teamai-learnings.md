# ADR-0003: Adopt signal-driven learnings from TeamAI-CLI (F12)

**Status:** Proposed
**Date:** 2026-09-09
**Decider:** AEGIS tech lead
**Spec:** F12 design supplement (`docs/superpowers/specs/2026-09-09-aegis-f12-teamai-learnings-design.md`)

## Context

AEGIS is an enterprise agent orchestration & governance platform. Review of
[Tencent/teamai-cli](https://github.com/Tencent/teamai-cli) — a team-collaboration
CLI that distributes skills/rules/MCP across 10+ AI agents and captures team
knowledge from session friction — surfaced ten techniques AEGIS lacks:

1. **Friction-based knowledge capture** — TeamAI only shares learnings when a
   session hit real friction (interruptions, corrections, denied tools,
   retries), with scale signals capped so they can never fire alone. AEGIS
   auto-compounds on volume (`ShouldAutoCompound`: ≥3 workspaces, confidence
   ≥0.8, age ≤7d), which can compound noise.
2. **Codebase graph into grounding** — TeamAI returns exact `Sources:` file
   paths from a tree-sitter AST graph. AEGIS grounding returns pgvector hits
   without precise source references.
3. **Role/tag capability scoping** — TeamAI scopes skill distribution by role
   and tag. AEGIS capability tokens carry flags but not role/tag scope.
4. **Intervention-rate metric** — TeamAI reports intervention rate as a quality
   signal. AEGIS F11 observability does not measure human intervention.
5. **Redaction as a shared primitive** — TeamAI applies one redaction helper at
   every boundary. AEGIS has `knowledge.Blocked()` — a predicate that *refuses*
   PII payloads — but **no redaction transform at all**, and nothing applied to
   audit or session data.
6. **Relevance precheck for grounding** — TeamAI skips retrieval when a task is
   unrelated. AEGIS grounds every run, spending its deadline on runs that need
   none.
7. **Centralised hook/interceptor config** — TeamAI declares hooks once and
   distributes everywhere. AEGIS F7 interceptors are per-node.
8. **Knowledge-gap feedback loop** — TeamAI records recall hit/miss/top-score
   and feeds it back into the capture decision, so a retrieval failure becomes
   the signal to create knowledge. AEGIS's `Guarded.Retrieve` records nothing,
   so the platform cannot learn where its knowledge base is thin.
9. **Knowledge-base lifecycle** — TeamAI has confidence writeback, prune,
   hot/cold, staleness and promotion. AEGIS has decay and an entry gate, but no
   prune, promotion, staleness or hotness.
10. **Capability matrix as a published contract** — TeamAI publishes a
    13 × 10 capability matrix with explicit gaps. AEGIS F7 supports multiple
    engines with no published matrix (the review found the proxy is HTTP-only,
    undisclosed).

Techniques 8 and 9 were not in the first draft of this ADR. They are the two
that make the others compound: without 8, friction capture (1) measures effort
but never learns coverage; without 9, the Knowledge Plane accumulates without
ever reclaiming or promoting.

## Options

1. **Adopt all ten (F12)** — extend existing F3/F6/F7/F10/F11 components.
2. **Adopt a subset** — e.g. only the cost-savers (D6) and the loop (D1 + D8).
3. **Reject** — AEGIS's governance-first model is sufficient.

**Why not Option 2.** The subset is tempting because D1/D6/D8 are the cheapest
and most immediately measurable. But D5 (redaction) and D3 (role/tag
attenuation) are *security* items that only get harder to retrofit once more
call sites exist, and D9 is the hedge that makes retrieval useful while the
embedder is still a mock. Deferring them trades a small schedule win for
compounding rework.

**Why not Option 3.** AEGIS's governance model answers "may this action
happen"; it says nothing about "is the platform learning". TeamAI's signal
layer is orthogonal to governance, not in tension with it.

## Decision

**Option 1 — adopt all ten as F12**, scoped to existing components with
interfaces, formulas, and acceptance criteria. Rationale:

- All ten are **additive** — they extend existing components (knowledge,
  capability, metrics, audit, router) without changing contracts.
- They align with AEGIS's own principles: D6/D8 reduce cost (Budget, N3
  fail-open for auxiliary); D5 preserves N5 without leaking PII; D3 reduces
  attack surface (N4/S9); D9 makes retrieval ranking robust to a weak embedder.
- They are **signal-driven**, matching TeamAI's strength, while AEGIS keeps its
  governance invariants.

### What we explicitly do NOT adopt

TeamAI distributes free-form shell commands (`command: 'bash -lc "..."'`) from
a shared repo to every member's machine, gated only by Merge Request review.
Reproducing that gateway→node would turn the gateway into a remote-code-execution
distribution channel targeting node hosts — a direct contradiction of the
`--cap-drop=ALL --read-only --user 10001` container model (arch §11.2) and S1.

**D7 therefore distributes references to vetted, pre-installed interceptors —
never executable strings.** Unknown hook ids are dropped, args are passed as an
`execFile` argv vector (never through a shell), hooks execute inside the run's
sandbox rather than on the node host, the policy is signed, and S1 lint is
extended to reject any reintroduction of a `command:` key.

We also do not adopt git-as-database for runtime state, nor frontmatter as the
confidence writeback target (D9 uses a column).

## Consequences

- **Pro:** lower knowledge noise (D1), self-closing knowledge loop (D8),
  bounded KB growth and embedder-independent ranking (D9), lower grounding
  cost (D6), precise code references for Profile B (D2), reduced attack surface
  (D3), quality signal (D4), PII-safe audit (D5), consistent and *safe*
  interceptor policy (D7), no silent capability drift (D10).
- **Con — scope is larger than a file count suggests.** D5 requires **writing a
  redaction transform that does not exist** (today there is only a `Blocked`
  predicate), D2 requires a GitNexus adapter, D9 requires a migration plus a
  scheduled job, and D7 requires a signed policy-distribution channel with an
  allowlist. This is closer to ten features than ten files; budget 2–3 weeks,
  not 2.
- **Con — one hard dependency.** D5 is blocked on fixing the fire-and-forget
  audit append (`internal/audit/middleware.go:55-57`, still swallowing errors
  on a request-scoped ctx). Redaction on a write path that can silently drop
  rows is untestable in production.
- **Con — deferred decisions:** D2's backend (GitNexus reuse vs. tree-sitter)
  and D2's Profile-B→lane mapping (`LaneCode` does not exist; lanes are
  `fast`/`ops`/`slow`); D4's alert threshold needs a usage baseline.

## When to revisit

- If D2's GitNexus adapter proves insufficient, revisit a lightweight
  tree-sitter parser.
- If D4's intervention-rate threshold cannot be calibrated from real usage,
  ship the metric + panel only and keep the alert behind a config flag.
- If D1's friction weights prove mis-calibrated against real runs, retune the
  constants — but keep the two invariants: no single signal fires alone, and
  the score is not normalised to [0,1] (saturation destroys discrimination).
- When a real embedder replaces `HashEmbedder`, re-evaluate D9's ranking
  weights — the behavioural signal should complement similarity, not dominate it.
