# AEGIS Phase F6 — Agent Control Surface Design Supplement

**Date:** 2026-09-09
**Phase:** F6 (Agent Control Surface, 2.5 weeks L1+L2)
**Status:** Approved (brainstorming session 2026-09-09)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §10 (MCP), §14 (budget), §15 (trust wrappers)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F6

---

## Purpose

This document supplements the main spec §F6 by capturing the
F6-specific decisions made during brainstorming. The main spec is the
architectural source of truth; this supplement records what was locked
in for F6 execution.

## Locked Decisions

### D1. Budget + cycle backends = PostgreSQL + Redis + in-memory fallback

Per spec §F6.4 the budget is shared per `task_id` (Postgres row-level
lock per task), and the cycle hash lives in Redis (cluster-wide
fingerprint set). F6 ships:

- `TaskBudget` interface with `PostgresTaskBudget` (production) +
  `InMemoryTaskBudget` (dev fallback). Same pattern as F5's
  `IdempotencyStore`.
- `CycleDetector` interface with `RedisCycleDetector` (production
  SHA-256 + Redis SET with TTL) + `InMemoryCycleDetector` (dev
  fallback).

Selection is by env: `AEGIS_F6_BACKEND=memory|redis|postgres`
(default `memory` so dev runs without infrastructure).

### D2. Untrusted wrap boundary = stream layer

Per spec §F6.4, `<aegis-untrusted-output>` is applied ONLY when
`RunResult` is serialized for **agent** consumption. F6 ships:

- `stream.MarshalForAgent(v any) ([]byte, error)` — wraps with
  `<aegis-untrusted-output>\n{...}\n</aegis-untrusted-output>`.
- `stream.MarshalForHuman(v any) ([]byte, error)` — clean text (current
  behavior).
- Existing SSE/MCP paths select by consumer identity (from
  `auth.Principal.Kind == KindAgent`).

### D3. 8 MCP tools (5 visible, 3 hidden per S11)

Visible (in schema):
1. `aegis_dispatch` — agent launches another run
2. `aegis_await` — long-poll for run completion
3. `aegis_cancel` — stop a running run
4. `aegis_get_run` — fetch run summary
5. `aegis_list_runs` — list runs for a workspace

Hidden (NOT in schema, but registered in code so they remain
callable by the system):
6. `aegis_approve` — internal use only
7. `aegis_delegate` — internal use only
8. `aegis_suspend` — internal use only

> **Superseded:** 6–8 are no longer registered. A hidden tool could still be
> called by name over HTTP, and nothing in the gateway called them. Humans
> make these decisions over REST.

Enforcement: `tests/lint/mcp_schema_clean.sh` greps the rendered
MCP schema (post-build artifact) for the three forbidden tool names
and fails on any hit.

### D4. D0 flag intersection at request time

Every authenticated request computes
`effective_flags = token.claimed_flags ∩ principal.flags_now`. The
principal's current flag set comes from F3 IdentityProvider
(`auth.IdentityProvider.GetPrincipalFlags(id)`). If a token claims a
flag the principal just lost, the request returns 403.

Implementation: new `internal/authz/intersect.go` reads the
`principal.Claims.Flags` from context, calls IDP, returns
`errors.IsMismatch` when intersection is empty.

### D5. D1–D3 attenuation checks at issuance

F4 already attenuates (depth, scope, budget). F6 adds:

- **D1** depth-decreases: derived.depth < parent.depth
- **D2** scope-attenuates: derived.scope ⊆ parent.scope (set-compare)
- **D3** budget-shares: derived.budget_id == parent.budget_id (or
  child inherits parent's budget; new budget_ids only at root)

Enforced in `internal/identity/capability_token.go:MintDerivedToken`.

### D6. Cycle detection = SHA-256(node_id, engine, normalize(prompt))

Per spec §F6.4, normalize = lowercase + collapse whitespace + remove
filler words. The hash is stored per `task_id`; reject on the 3rd
occurrence.

Implementation:
- `internal/budget/cycle_detector.go` builds the fingerprint and
  consults the Redis SET (or in-memory map for dev).
- 3rd hit returns `ErrCycleDetected`; the calling handler responds
  409 with a `cycles` array of the previous fingerprints.

### D7. T6 SIGINT ≤ 5s via dispatcher fanout

`internal/agentctl/dispatcher.go` keeps an in-process map of
`run_id → cancel_channel`. On human suspend, the dispatcher
publishes F7 NATS `run.cancel` (already wired from F5 escalation)
to each affected run; the node daemon's interceptor (F7, already
shipped per commit `9a4d7d4`) translates cancel → SIGINT.

Latency budget: publish path is in-process; F7 NATS roundtrip is
≤ 100ms; node daemon handler is fire-and-forget. End-to-end
≤ 5s is comfortably met.

### D8. Budget threshold semantics

Per spec §F6.2: at 100% (spent ≥ limit), new dispatches are blocked
with 429, but already-running tasks complete. Implementation:
`TaskBudget.TryCharge(task_id, amount)` returns nil if
`spent + amount ≤ limit`, else `ErrBudgetExceeded`.

80% threshold triggers a warning event (not a block) on the
audit ledger — used by the Admin Console "Watch" panel (F5b).

## F6 Task Decomposition (final)

1. **Pre-flight** — verify F0-F5b still green + Postgres + Redis reachable.
2. `internal/authz/intersect.go` + `intersect_test.go` (D0).
3. `internal/budget/task_budget.go` (interface + InMemoryTaskBudget).
4. `internal/budget/cycle_detector.go` (interface + InMemoryCycleDetector).
5. Postgres + Redis backends (PostgresTaskBudget, RedisCycleDetector).
6. `<aegis-untrusted-output>` wrapper in `internal/stream/`.
7. `internal/router/mcp_server.go` extension — 8 tools (3 hidden) + S11 lint.
8. `internal/identity/capability_token.go` D1/D2/D3 attenuation checks.
9. `internal/agentctl/dispatcher.go` (T6 cancellation fanout).
10. S7 agent-cannot-approve test (`tests/authz/agent_approve_denied_test.go`).
11. S9 attenuation property test (`tests/authz/attenuation_property_test.go`).
12. Final verification + tag `v0.1.0-f6-mcp-budgets`.

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F6-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §10 (MCP), §14 (budget), §15 (trust wrappers)
- Main spec: §F6 (acceptance criteria, deliverables)
- F4 deliverables: `internal/capability/` (token issuance, Claims, attenuate)
- F5 deliverables: `internal/approval/escalation.go` (escalation logic), `internal/approval/notifier.go`
- F5b deliverables: Admin Console (Watch panel shows 80% budget warning)
- F7 deliverables: NATS `run.cancel` interceptor (consumed by F6 dispatcher)

---

*End of F6 supplement. Hand off to writing-plans skill for implementation plan.*
