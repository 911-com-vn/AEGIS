# AEGIS Phase F2 — Gateway Core Design Supplement

**Date:** 2026-09-07
**Phase:** F2 (Gateway Core, 3 weeks)
**Status:** Approved (brainstorming session 2026-09-07)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §6, §7, §8, §10
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F2

---

## Purpose

This document supplements the main spec §F2 by capturing the **decisions
made during F2 brainstorming** that go beyond or refine the spec's
prescriptive guidance. The main spec is the architectural source of truth;
this supplement records what was locked in F2 scoping.

## Locked Decisions

### D1. HTTP framework = Go Fiber v3

Per spec §24.1 ("Fiber v3 / Chi") confirmed. Fiber v3 chosen for:

- Native SSE support (`c.SendStream`)
- Middleware chain clarity for auth/idempotency
- Active development, current major

### D2. Client streaming = BOTH SSE + WebSocket

- **SSE** for `/api/v1/runs/{id}/events` — human/dashboard clients; read-only stream
- **WebSocket** for the MCP server surface (`/mcp`) — agent clients; bidirectional

Two transports, two endpoints, two client populations.

### D3. NATS integration = Gateway subscribes NATS subjects

Gateway runs **one** NATS subscription per process on `aegis.v1.*.run.>` (the AEGIS_RUNS stream from F1). Events fan out to per-connection SSE/WS subscribers via in-memory pub/sub. Bounded by `collapse` (Task 9) for backpressure.

This means:
- Gateway does **not** open NATS subscriptions per client connection (avoids scaling bottleneck)
- Events survive Gateway restart only as long as NATS retains them (F1 daemon has disk buffer for Gateway-down case)
- Per-spec retention: AEGIS_RUNS = 7 days / 20 GB

### D4. Test strategy = BOTH unit mocks + e2e integration

- **Unit tests** (`tests/unit/gateway/`): Go-only, in-process. Mock WSS client implements `gorilla/websocket` server-side to simulate node daemons. Run on every push.
- **E2E tests** (`tests/e2e/gateway_daemon_test.go`): Spawns actual F1 daemon + NATS container via Docker. Verifies Gateway subscribes → daemon publishes → SSE delivers. Run on push to `main` + manual trigger; skipped on PR to keep CI fast.

### D5. Lane classifier = Keyword + score threshold

Per spec §7.1 "no LLM" — implemented as keyword match + threshold-based score:
- Keyword + argTemplate similarity score
- Threshold: ≥ 0.78 → match
- Below threshold → fall through to agent script generation (Profile A flow per spec §F4)
- File: `internal/router/lane_keywords.json` (built from Skill Library over time)

### D6. Fair-share = 3-level round-robin (dept → workspace → principal)

Per spec §7.3 baseline + F2 brainstorming extension:
- Level 1: `dept_id` (cost-allocation unit)
- Level 2: `workspace_id` (data-partition unit) — **new in F2**, complements spec's 2-level RR
- Level 3: `principal_id` (per-user fairness)
- Anti-starvation: 15 min wait → bump to P1 (never to P0)

### D7. NATS SDK = same as F1 (`@nats-io/nats-core` + `@nats-io/transport-node` v3.4.0)

Gateway uses the same packages as F1 daemon (cross-implementation consistency).

## F2 Task Decomposition (final)

1. Pre-flight — Go 1.23+ + NATS + Docker verify
2. Gateway entrypoint — Fiber v3 + `/healthz` + graceful shutdown
3. Lane classifier — keyword + score ≥0.78
4. Asynq queue + scheduler — P0/P1/P2 priorities
6. Fair-share 3-level (dept → workspace → principal)
7. Node registry + dispatcher (least-connection)
8. SSE stream — Last-Event-ID resume
9. WS stream (MCP surface)
10. Backpressure + collapse (2MB / 2000 events)
11. Idempotency layer — TTL 24h
12. NATS subscriber + fan-out to SSE/WS
13. Headless API endpoints (POST /runs, GET /runs/{id}, etc.) + auth middleware
14. MCP server surface (basic)
15. Mock WSS client + e2e integration test (batched)
16. Final verify + tag `v0.1.0-f2-gateway`

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F2-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §6 headless API, §7 Gateway/lanes/fair-share, §8 idempotency/resume/backpressure, §10 MCP server, §24.1 tech stack
- Main spec: §F2 (full task descriptions), §1.5 repo layout
- F0 deliverables (already shipped): Go module, internal/schemagen/, Makefile, T9 lint, CI workflow, ADRs
- F1 deliverables (already shipped): NATS JetStream client (Gateway uses same SDK), `aegis.v1.*.run.>` subject schema, AEGIS_RUNS stream config, mock agents for e2e tests, container module with §11.2 flags (Gateway spawns nothing itself; nodes do)
- ADR-0001 (codegen deferral) applies — schemas already locked in F0

---

*End of F2 supplement. Hand off to writing-plans skill for implementation plan.*