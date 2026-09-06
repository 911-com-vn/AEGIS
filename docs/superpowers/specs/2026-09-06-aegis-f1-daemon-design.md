# AEGIS Phase F1 — Node Daemon Design Supplement

**Date:** 2026-09-06
**Phase:** F1 (Node Daemon + Tunnel + Container Isolation, 3 weeks)
**Status:** Approved (brainstorming session 2026-09-06)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §11
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F1

---

## Purpose

This document supplements the main spec §F1 by capturing the **decisions
made during F1 brainstorming** that go beyond or refine the spec's
prescriptive guidance. The main spec is the architectural source of truth;
this supplement records what was locked in F1 scoping.

## Locked Decisions

### D1. Event bus = NATS JetStream

Per spec §F1.4, NATS JetStream is preferred; this brainstorming confirms it.

- Single-node NATS server for F1 dev (cluster comes in F9).
- Subject schema: `aegis.v1.<workspace_id>.<domain>.<node_id>.<run_id>.<type>`
  per arch §5.3 (schema_major `v1` in subject enables rolling upgrades).
- Stream `AEGIS_RUNS` with retention 7 days / 20 GB.
- No `EventBus` abstraction in F1 — direct NATS client. Abstraction deferred
  unless a second backend appears.

### D2. Mock agent = both in-container AND in-process

Per the user's choice in brainstorming.

| Mock | Where | Purpose | Lives in |
|---|---|---|---|
| In-process stub | Test runs daemon locally without Docker | Unit + fast integration tests | `node-daemon/test-fixtures/mock-agent-inline.mjs` |
| In-container stub | Verifies container pipeline (cgroups, --read-only, user) | E2E / chaos tests | `node-daemon/test-fixtures/mock-agent.mjs` — shipped in `Dockerfile.aegis-worker` |

The in-container stub prints `"hello"` every 100 ms (per spec §F1.4).
The in-process stub emits structured JSONL events for assertion.

### D3. CI strategy = Docker-in-Docker (docker:dind)

Per the user's choice. GitHub Actions `docker:dind` service in privileged
mode. Plan workflow:

- **Lint + unit + in-process integration**: every push + PR (fast)
- **Container tests (docker:dind)**: every push to `main` + every PR (slower)
- **Image layer cache**: use `actions/cache@v4` for `~/.docker` build cache

### D4. Plan task structure = 15 tasks, batched where same-shape

Following the F0 plan shape (bite-sized TDD steps). Tasks 7 + 8 (both
mock agents) and Tasks 10–12 (test files) batched in single dispatches.

### D5. Local dev workflow

Ship `bin/dev-node.sh` that:
1. Starts NATS via `docker run -d --name aegis-nats-dev nats:2.10 -js`
2. Starts Node daemon in foreground with `AEGIS_GATEWAY_WSS_URL=ws://localhost:8443/tunnel`
3. Exits cleanly on Ctrl-C, tears down NATS container

Plus `docker-compose.dev.yml` for users who prefer compose.

### D6. Node.js runtime version

- Container image: `node:22-bookworm-slim` (per arch §11.3, current LTS)
- Local dev: any Node.js ≥ 20 (matches `package.json` `engines.node`)
- `tini` as PID 1 to reap zombie processes (per arch §11.3)

## F1 Task Decomposition (final)

1. Node Daemon skeleton (package.json, daemon.mjs entrypoint, tunnel stub)
2. NATS JetStream client (nats_client.mjs)
3. Tunnel module (WSS outbound + reconnect + backoff + jitter)
4. Event buffer (200MB ring buffer to disk)
5. Container module (docker run with all arch §11.2 flags)
6. Wrapper interceptor (spawn + parse JSONL stdout)
7. Mock agents — in-process + in-container (batched task)
8. Dockerfile.aegis-worker (multi-stage, tini PID1, non-root, ca-cert)
9. Container isolation tests — cgroups + no-root + readonly (batched)
10. T2 partial — gateway kill test + event-seq-monotonic test (batched)
11. CI workflow update — add docker:dind service for container tests
12. Local dev workflow — bin/dev-node.sh + docker-compose.dev.yml
13. Ansible node provisioning — deploy/ansible/node-setup.yml
14. Final verification + tag v0.1.0-f1-daemon

## Open Items for F1 (none)

No open questions — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins (e.g., if a future amendment
to spec §F1 changes an event-bus decision). The supplement exists to
record F1-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §11 Node Worker / §11.2 cgroups / §11.3 image / §5 event envelope
- Main spec: §F1 (full task description) / §1.5 repo layout / §7.4 standby (N6)
- ADR-0001 (codegen deferral) applies — schemas already locked in F0
- F0 deliverables this phase depends on: envelope.v1 schema, Makefile, T9 lint

---

*End of F1 supplement. Hand off to writing-plans skill for implementation plan.*