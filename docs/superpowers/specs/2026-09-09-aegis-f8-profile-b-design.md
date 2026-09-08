# AEGIS Phase F8 — Profile B (SDLC Factory) Design Supplement

**Date:** 2026-09-09
**Phase:** F8 (Profile B, 3.5 weeks L1+L2)
**Status:** Approved (brainstorming session 2026-09-09)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §13 (Profile B SDLC Factory), §14.1 (cache invariant)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F8

---

## Purpose

This document supplements the main spec §F8 by capturing the
F8-specific decisions made during brainstorming. The main spec is the
architectural source of truth; this supplement records what was locked
in for F8 execution.

## Locked Decisions

### D1. CAS lease = NATS KV `kv.create` (per spec §F8.4)

`node-daemon/lease.mjs` wraps the existing `createNatsClient()` (F2)
and uses `nats.kv.create(bucket, key, value)` for atomic CAS.
Two concurrent attempts on the same key → only one wins; the loser
gets a `kv.KeyNotFound` or `kv.KeyExists` error.

Bucket layout: one `aegis_lease_<workspace>` bucket per workspace
(so the gateway can scope bucket creation to authorized calls).

### D2. Worktree path = sibling of repo (arch §13.3)

`<repo-parent>/.aegis-worktrees/<workspace>/<ticket-slug>/`

NOT nested inside the repo. `node-daemon/worktree.mjs` runs:
```bash
git worktree add --detach <path> <base-sha>
```

Per arch §13.3 — sibling layout so the worktree's parent directory
is the repo's parent, not the repo itself. Tests verify the prefix
exclusion explicitly.

### D3. Plan Approval Gate triggered by Linear priority

Spec §F8.2: "Plan Approval Gate at stage 3 holds for P0 tasks."
We interpret P0 broadly as `priority ∈ {0, 1}` (Linear's P0/P1).
Stage 1 generates `implementation_plan.md`, then:

- If priority ∈ {0, 1}: create an `approval` row (F5) with the
  approval subject = plan + ticket link; halt the run. Resumes
  when human calls `aegis_approve` (hidden MCP tool, F6) or
  approves via Admin Console screen 1 (F5b).
- Otherwise (P2/P3): proceed straight to Stage 2.

### D4. 3-iteration cap = local loop counter (spec §F8.4)

Per arch §13.2: "loop stops at 3 iterations; 4th+ rejected." The
loop variable is per-run on Stage 3 (Code) only. After the 3rd test
failure, the workflow records `run.outcome=exceeded_iteration_cap`
and DOES NOT push. The F6 budget cap is the outer ceiling (whichever
hits first wins — if F6 budget hits 100% before iteration 3, that's
the stopping condition; vice versa, if iteration 3 hits before budget,
that's it).

### D5. Stage transitions → NATS RunEvent stream

Each stage produces an event published via the F2 NATS stream
(bus-style). Events: `profile_b.stage.start`, `profile_b.stage.done`,
`profile_b.stage.fail`. Admin Console "Runs" screen (F5b) renders
them live.

### D6. Linear webhook → MCP dispatch (T2 survival)

Linear webhook hits `/api/v1/webhooks/linear`. Adapter extracts
ticket + calls `aegis_dispatch` MCP with `mode="profile_b"` and
the full ticket payload. This is fire-and-forget over NATS, so
T2 (kill Gateway → in-flight Profile B run completes) holds: the
node-daemon received the dispatch and continues to run even if the
gateway drops. The workflow's lease + worktree + stages are all
node-daemon-side.

### D7. Plan Approval reuses F5 approval API

Instead of inventing a parallel "plan" approval type, F8 uses the
existing F5 `approval.create` with a synthetic payload that records
"this approval is for ticket ENG-123 plan v3". Linking back via
`Payload["ticket"] = "ENG-123"`. The Admin Console "Approvals"
screen (F5b) already supports authority_chain + payload inspection.

## F8 Task Decomposition (final)

1. **Pre-flight** — verify F0-F7 still green + NATS reachable.
2. `node-daemon/lease.mjs` (NATS KV CAS + clean interface) + tests.
3. `node-daemon/worktree.mjs` (sibling lifecycle) + tests.
4. `packs/super_app/adapters/linear.webhook.json` (mapping config).
5. `node-daemon/linear/adapter.mjs` (webhook receive + HMAC verify via F5 pattern + dispatch).
6. `node-daemon/executors/sdlc.mjs` skeleton — 6 stages as async functions, no behavior.
7. Stage 1 (Plan) + Plan Approval Gate wiring to F5 approval create.
8. Stage 2 (Blast Radius) reading `.codegraph/` (gitnexus output).
9. Stage 3 (Code) with 3-iteration cap.
10. Stages 4-6 (Test, PR, Done) + final state cleanup.
11. 4 integration tests (profile_b_e2e, three_iteration_cap, worktree_sibling, lease_cas).
12. Final verification + tag `v0.1.0-f8-profile-b`.

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F8-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §13 (Profile B), §14.1 (cache invariant)
- Main spec: §F8 (acceptance criteria, deliverables), §F5 (approval flow reused by Plan Approval Gate), §F6 (budget as outer cap)
- F1 deliverables: node-daemon container (`/var/data/workspaces/`) — same pattern as worktrees
- F2 deliverables: NATS JetStream (lease bucket + RunEvent stream)
- F5 deliverables: Approval HITL flow + webhook HMAC verification pattern
- F5b deliverables: Admin Console (Approvals screen renders synthetic plan approvals; Runs screen renders stage events)
- F6 deliverables: TaskBudget (`exceeded_iteration_cap` integrates with budget exhaustion)
- F7 deliverables: Proxy + Hook interceptors handle the actual CodingAgent invocation

---

*End of F8 supplement. Hand off to writing-plans skill for implementation plan.*
