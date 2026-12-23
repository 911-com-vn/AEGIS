# AEGIS Platform — Master Implementation Specification

**Version:** 1.0.0 (companion to `AEGIS_PLATFORM_ARCHITECTURE.md` v1.1.0)
**Date:** 2026-09-06
**Scope:** L2 — installable product (36-week build, 2–3 engineers)
**Status:** Draft for Review
**Companion doc:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../architecture/AEGIS_PLATFORM_ARCHITECTURE.md)

---

## §0 Document Purpose & Scope

### 0.1 What this doc IS

This is the **implementation playbook** for AEGIS — it answers:

- *What files exist, in which package, created in which phase?*
- *What tests prove each invariant N1–N6 / T1–T9 holds?*
- *What is the build order and what blocks what?*
- *What does each phase deliver as a runnable demo?*
- *What are the concrete acceptance criteria per phase?*

### 0.2 What this doc IS NOT

It does **not** re-justify the architecture. For *why*, refer to the companion
`AEGIS_PLATFORM_ARCHITECTURE.md` (architecture doc). This spec cross-references
the architecture doc by `§X.Y` notation. Every duplication is a defect.

### 0.3 Scope decisions (locked at start of F0)

| Decision | Choice | Rationale |
|---|---|---|
| Deployment mode | **L2** (installable product) | §27.1 of arch doc; L1 left as fallback |
| Bootstrap | `aegis init` command (§27.5) | Required for L2 installability |
| Admin Console | 6 screens (§27.7) | Required because approval is fail-closed |
| Core / Pack / Deployment split | Enforced from F0 | N6 + T9 test |
| Identity source | AEGIS table is source of truth, IdP sync-only | §27.6 (Q8 resolved) |
| Q1–Q12 | Link out to §26 of arch doc; tracked in Linear | Per agreed scope |

### 0.4 Conventions

- Every cross-reference uses format `§X.Y` (arch doc) or `§Fx` (this spec).
- "MUST" / "MUST NOT" / "SHOULD" / "MAY" follow RFC 2119.
- File paths are relative to repo root `/Users/macbook/AI/AEGIS/`.
- Test IDs `T1..T9` map to §0.3 of arch doc; `Tn+` denotes new tests introduced by this spec.

---

## §1 Foundation & Cross-Cutting Concerns

### §1.1 Invariant ↔ Test Matrix

The architecture doc defines 6 invariants (N1–N6) and 9 enforced tests (T1–T9).
This spec binds each invariant to the **concrete test file** that proves it,
and the **phase** that introduces that test.

| Invariant | Test | Test location | Phase |
|---|---|---|---|
| **N1** Contract-first | T8 (envelope forward-compat) | `tests/integration/envelope_v1_v2_test.go` | F0 |
| **N2** Planes independent | T1, T2, T3 | `tests/chaos/plane_isolation_test.go` | F2, F11 |
| **N3** Fail-open auxiliary / fail-closed danger | T1 (knowledge dead) | `tests/chaos/knowledge_down_test.go` | F10, F11 |
| **N4** Agent: first-class capability, second-class authority | T4, T5, T6 | `tests/authz/agent_cannot_approve_test.go`, `tests/authz/delegation_cycle_test.go`, `tests/authz/suspend_test.go` | F6 |
| **N5** No action without human traceable | T7 | `tests/audit/authority_chain_test.go` | F3 |
| **N6** Core knows no specific enterprise | T9 | `tests/lint/no_org_names_in_core.sh` | F0 (run in CI from F0 onward) |

**Enforcement policy:** Tests T1–T9 are **CI-blocking** from the phase they are
introduced onward. Removing a test requires architecture-doc amendment.

### §1.2 Schema Cross-Cutting (locked in F0)

Four schemas are cross-cutting and MUST be defined before F0 ends:

| Schema | Owner | Consumers | Storage |
|---|---|---|---|
| `envelope.v1.json` (§5.1 of arch) | Gateway | All planes | Source: `schemas/envelope.v1.json`; generated Go/TS/Dart types in `schemas/gen/` |
| `principal.v1.json` (§3.1 of arch) | Identity | Gateway, MCP, Admin | `schemas/identity/principal.v1.json` |
| `capability_token.v1.json` (§4.2 of arch) | Gateway, MCP | All | `schemas/identity/capability_token.v1.json` |
| `audit_event.v1.json` (§20.4 of arch) | Audit ledger | All planes | `schemas/audit/audit_event.v1.json` |

**Single source rule:** Go types, TS types, Dart types are **generated** from the
same JSON Schema files. No hand-written type definitions for these four.

**Generation tooling:** `schemas/gen/gen.go` using
[`invopop/jsonschema`](https://github.com/invopop/jsonschema) for Go and
`quicktype` for TS/Dart. Generated code lives in `schemas/gen/{go,ts,dart}/`
and is **gitignored** — regenerated on every CI build.

### §1.3 Security Baseline (S1–S12 — concrete checklists)

The arch doc §20.2 defines 12 hard rules. This spec adds **how to verify each
is true at any commit**.

| Rule | Concrete verification | Tool | Phase |
|---|---|---|---|
| **S1** No `--dangerously-skip-permissions` | grep + lint | `tests/lint/no_dangerous_flags.sh` | F1 |
| **S2** No CORS `*` | grep on Gateway source | `tests/lint/no_cors_wildcard.sh` | F2 |
| **S3** No endpoint without auth (except `/healthz`) | middleware test | `tests/authz/anonymous_blocked_test.go` | F2 |
| **S4** Destructive needs confirm-string | E2E | `tests/approval/destructive_confirm_test.go` | F5 |
| **S5** Egress allowlist | network test | `tests/network/egress_allowlist_test.go` | F3 |
| **S6** Audit append-only | SQL grant + trigger test | `tests/audit/immutable_test.go` | F3 |
| **S7** Agent principal never has `approve.max_risk ≥ write.shared` | unit test on cap token issuance | `tests/authz/agent_approve_denied_test.go` | F6 |
| **S8** Output marked untrusted | unit test on RunResult wrapper | `tests/trust/untrusted_wrap_test.go` | F6 |
| **S9** Attenuation only, depth decreases, budget shares | property test | `tests/authz/attenuation_property_test.go` | F6 |
| **S10** Audit carries full authority_chain | unit + SQL query test | `tests/audit/full_chain_test.go` | F3 |
| **S11** No `aegis_approve/delegate/suspend` in MCP schema | grep on MCP schema file | `tests/lint/mcp_schema_clean.sh` | F6 |
| **S12** Human kill-switch faster than agent spawn | load test | `tests/chaos/kill_switch_latency_test.go` | F11 |

### §1.4 Observability Baseline (17 metrics + SLO + alert)

The arch doc §22 lists 17 metrics. This spec binds each to:

1. **Where it is emitted** (file:line once code exists)
2. **SLO target** (numeric, from §22.1 of arch)
3. **Alert rule** (PromQL + threshold + paging)

| Metric | Emit at | SLO | Alert |
|---|---|---|---|
| `aegis.lane.{fast,ops,slow}.latency.p95` | `internal/metrics/lane.go` | <5s/<8s/<20m | page on 15m sustained breach |
| `aegis.dispatch.latency.p95` | `internal/metrics/dispatch.go` | <500ms | warn on 5m sustained >400ms |
| `aegis.stream.first_token.p95` | `internal/stream/metrics.go` | <2s | page on >3s for 10m |
| **`aegis.prompt_cache.hit_rate`** | `internal/stream/cache.go` | **no regression** | **page on >20% drop** |
| `aegis.tokens_per_task` | `internal/budget/counter.go` | trending down | monthly review |
| `aegis.knowledge.retrieve.latency.p95` | `internal/knowledge/metrics.go` | <150ms | page on >200ms for 5m |
| `aegis.knowledge.injection.used_rate` | `internal/knowledge/usage.go` | >30% | warn if <20% for 24h |
| `aegis.skill.hit_rate` | `internal/knowledge/skill_metrics.go` | trending up | monthly review |
| `aegis.approval.decision_time.p50` | `internal/approval/metrics.go` | <5m | page on >10m for 30m |
| `aegis.approval.requests_per_task.p95` | `internal/approval/metrics.go` | <5 | warn on >8 |
| `aegis.run.orphan_rate` | `internal/cluster/orphan.go` | <1% | page on >5% |
| `aegis.delegation.depth.max` | `internal/authz/metrics.go` | ≤3 | page if ever =3 |
| `aegis.delegation.rejected_rate` | `internal/authz/metrics.go` | <5% | warn if >10% for 1h |
| `aegis.task.cost_usd.p95` | `internal/budget/metrics.go` | within budget | page if any task >limit |
| `aegis.fairshare.wait_time.p99` | `internal/queue/metrics.go` | <15m | page if >20m for 30m |
| `aegis.node.active_ratio` | `internal/cluster/standby.go` | monitor | monthly review |
| `aegis.symbolic.compression_ratio` | `internal/knowledge/symbolic.go` | measured | gate activation |

**SLO dashboard:** `deploy/grafana/aegis-slo.json` provisioned in F11.
**Alert routing:** `deploy/prometheus/alerts.yaml` provisioned in F11.

### §1.5 Repo Layout & Phase Annotation

Architecture doc §24.2 lists the target repo layout. This spec adds **which phase
creates each file or directory**, and which are *generated* vs hand-written.

```
aegis/
├── cmd/
│   ├── gateway/main.go              [F2]    hand-written, entrypoint
│   ├── opsrunner/main.go            [F4]    hand-written
│   └── aegis-cli/main.go            [F3b]   hand-written, `aegis init` + `aegis` admin
├── internal/
│   ├── config/                      [F2]    hand-written
│   ├── identity/
│   │   ├── principal.go             [F2]    hand-written, types from schema
│   │   ├── capability_token.go      [F6]    hand-written
│   │   └── authority_chain.go       [F3]    hand-written, N5
│   ├── authz/
│   │   ├── feature_flags.go         [F2]    hand-written
│   │   └── intersect.go             [F6]    hand-written, D0 enforcement
│   ├── router/
│   │   ├── http_router.go           [F2]    hand-written
│   │   ├── mcp_server.go            [F6]    hand-written, MCP surface
│   │   └── lane_classifier.go       [F2]    hand-written
│   ├── queue/
│   │   ├── scheduler.go             [F2]    hand-written, Asynq wrapper
│   │   └── fair_share.go            [F9]    hand-written
│   ├── budget/
│   │   ├── task_budget.go           [F6]    hand-written
│   │   └── cycle_detector.go        [F6]    hand-written
│   ├── cluster/
│   │   ├── node_registry.go         [F2]    hand-written
│   │   ├── standby_controller.go    [F9]    hand-written
│   │   └── dispatcher.go            [F2]    hand-written
│   ├── approval/
│   │   ├── broker.go                [F5]    hand-written
│   │   └── signer.go                [F5]    hand-written, Ed25519
│   ├── stream/
│   │   ├── sse.go                   [F2]    hand-written
│   │   └── backpressure.go          [F2]    hand-written
│   ├── knowledge/
│   │   ├── provider.go              [F10]   hand-written, interface
│   │   ├── noop_provider.go         [F10]   hand-written, DEFAULT
│   │   ├── pg_provider.go           [F10]   hand-written
│   │   ├── grounding.go             [F10]   hand-written
│   │   └── redactor.go              [F10]   hand-written
│   ├── audit/ledger.go              [F3]    hand-written, append-only
│   └── metrics/prometheus.go        [F2]    hand-written
├── node-daemon/
│   ├── daemon.mjs                   [F1]    hand-written
│   ├── interceptors/
│   │   ├── proxy.mjs                [F7]    hand-written
│   │   ├── hook.mjs                 [F7]    hand-written (Claude OAuth)
│   │   └── wrapper.mjs              [F1]    hand-written
│   ├── container.mjs                [F1]    hand-written, §11.2
│   ├── worktree.mjs                 [F8]    hand-written
│   └── executors/
│       ├── business_ops.mjs         [F4]    hand-written
│       └── sdlc.mjs                 [F8]    hand-written
├── ops-scripts/                     [F4]    hand-written, Profile A scripts
├── admin-console/                   [F5b]   hand-written, 6 screens
│   ├── package.json
│   └── src/{approvals,runs,principals,workspaces,nodes,audit}/
├── packs/                           [F4]    example pack, dogfood
│   └── super_app/{pack.json,skills/,wiki/,roles.json,adapters/}
├── schemas/
│   ├── *.json                       [F0]    hand-written, JSON Schema
│   └── gen/                         [F0]    GENERATED, gitignored
│       ├── gen.go                   [F0]    generator entrypoint
│       └── {go,ts,dart}/            [F0]    generated types
├── migrations/                      [F3, F10] SQL files
│   ├── 0001_audit_ledger.sql        [F3]
│   ├── 0002_principals_flags.sql    [F3]
│   ├── 0003_agent_memory_hub.sql    [F10]
│   └── 0004_knowledge_records.sql   [F10]
├── docker/
│   ├── Dockerfile.gateway           [F2]
│   ├── Dockerfile.aegis-worker      [F1]
│   ├── Dockerfile.ops-runner        [F4]
│   └── docker-compose.yml           [F2]
├── deploy/
│   ├── ansible/                     [F2]    hand-written
│   ├── terraform/                   [F9]    optional, hand-written
│   ├── grafana/aegis-slo.json       [F11]
│   └── prometheus/alerts.yaml       [F11]
├── tests/
│   ├── lint/                        [F0..F11]  shell scripts
│   ├── unit/                        [F0..F11]  per-package
│   ├── integration/                 [F0..F11]
│   ├── authz/                       [F3, F6, F11]
│   ├── approval/                    [F5]
│   ├── audit/                       [F3]
│   ├── knowledge/                   [F10]
│   ├── trust/                       [F6]
│   ├── network/                     [F3]
│   └── chaos/                       [F11]
└── docs/
    ├── architecture/                [F0]
    ├── superpowers/specs/           [F0]
    └── runbooks/                    [F11]
```

**Hand-written vs generated rule:** the **only** generated files are those in
`schemas/gen/`. Everything else (including the generator `schemas/gen/gen.go`)
is hand-written.

### §1.6 L1 vs L2 Delta (for reference)

If scope drops to L1 (internal-only dogfood), the following F3b and F5b can be
deferred or skipped:

| L2 add | Phase | If dropping to L1 |
|---|---|---|
| `aegis init` command | F3b | optional; manual SQL OK for internal |
| Bootstrap token mechanism | F3b | optional |
| Identity Adapter (`oidc`/`saml`/`ldap`/`local`) | F3 | can stick with `local`-only internal |
| DataSource connector abstraction | F4 | hardcode the one DB used by super_app |
| Skill Pack manifest/signing | F4 | keep scripts in `ops-scripts/` directly |
| Admin Console (6 screens) | F5b | optional; rely on Slack/email approval |

**Total L2 overhead: 6 weeks** (per arch doc §25 / §27.9).

---

## §F0 Phase F0 — Baseline + Schema Lock

**Duration:** 1.5 weeks (L2; 1 week L1)
**Demo:** `make test` passes; `aegis schema validate` checks all 4 cross-cutting
schemas; `make lint-no-org-names` passes T9.

### §F0.1 Goal

Lock the 4 cross-cutting schemas (§1.2). Stand up the repo skeleton, CI pipeline,
and the lint/T9 test that enforces N6 from day one. Produce baseline numbers
from existing operations for the metrics in §1.4.

### §F0.2 Acceptance Criteria

- [ ] **T8 enforced in CI**: `tests/integration/envelope_v1_v2_test.go` passes
- [ ] **T9 enforced in CI**: `tests/lint/no_org_names_in_core.sh` returns 0
- [ ] All 4 cross-cutting JSON Schemas in `schemas/`
- [ ] Go types in `internal/schemagen/` (hand-written per ADR-0001); sample unit test uses them
- [ ] `make test` green
- [ ] Baseline doc: `docs/baselines/{prompt_cache,tokens_per_task,approval_latency}.md`

### §F0.3 Deliverables

#### Files / Modules created

| Path | Purpose |
|---|---|
| `schemas/envelope.v1.json` | Event envelope contract (§5.1 of arch) |
| `schemas/identity/principal.v1.json` | Principal types |
| `schemas/identity/capability_token.v1.json` | Capability token shape |
| `schemas/audit/audit_event.v1.json` | Audit row schema |
| `schemas/gen/gen.go` | Generator entrypoint (uses `invopop/jsonschema`) |
| `schemas/gen/{go,ts,dart}/` | Generated types (gitignored) |
| `tests/integration/envelope_v1_v2_test.go` | T8 |
| `tests/lint/no_org_names_in_core.sh` | T9 |
| `.github/workflows/ci.yml` | CI: lint + test + T9 + T8 |
| `Makefile` | `make test`, `make lint`, `make schema-gen`, `make lint-no-org-names` |
| `docs/baselines/*.md` | Captured numbers from current prod |

#### Documentation

- ADR-0001: Why JSON Schema + codegen (not hand-written types)
- ADR-0002: Why L2 by default (link to §27.1 of arch)

### §F0.4 Implementation Notes

- **Generator choice**: `invopop/jsonschema` for Go is sufficient; consider
  `quicktype` for Dart/TS but evaluate in F0 if needed.
- **T9 grep pattern**: scan `internal/`, `node-daemon/`, `cmd/`, `schemas/`
  (excluding `packs/`) for forbidden tokens. Initial forbidden list (extend
  as discovered): `super_app`, `911sd`, `sd911`, `crm_orders`. Configurable
  via `tests/lint/forbidden_org_names.txt` reviewed in each Fx.
- **Baseline data**: pull from current `scripts/enterprise/feature_flags.mjs`
  usage logs and `agent_gateway_sdk.mjs` LLM call logs (read-only).

### §F0.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `envelope_v1_v2_test.go` | integration | T8 — schema_version field present, old consumer reads new field as no-op |
| `no_org_names_in_core.sh` | lint | T9 — zero matches |
| `principal_schema_test.go` | unit | generated type round-trips JSON |
| `capability_token_schema_test.go` | unit | generated type round-trips JSON |
| `audit_event_schema_test.go` | unit | generated type round-trips JSON |

### §F0.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| Existing prod code (`scripts/enterprise/*`, `qoder_bridge_server.mjs`) might leak org names — T9 fails immediately | T9 is a **gate**, not a target; failing T9 means we cannot move forward without fixing those files first. Likely needs a 2-day pre-F0 cleanup spike to sanitize those files (rename tokens, move org-specific bits into `packs/`). |
| Codegen tooling not in team experience | Use `invopop/jsonschema` (most common); budget 1 day for ramp-up |

### §F0.7 Out of Scope

- No runtime code yet (no `main.go`, no Gateway)
- No DB schema (migrations come in F3)
- No actual deployment

---

## §F1 Phase F1 — Node Daemon + Tunnel + Container Isolation

**Duration:** 3 weeks (L1 and L2)
**Demo:** `curl` an SSE stream from one agent running in a Docker container on
one node, started via the Node Daemon.

### §F1.1 Goal

Stand up the **Execution Plane** primitive: a Node.js daemon that runs a Coding
Agent inside a hardened Docker container, streams output as events, and survives
a temporary Gateway outage via a local disk buffer.

### §F1.2 Acceptance Criteria

- [ ] One agent (e.g., wrapper around a CLI like `codex` or `claude-code`) runs
      inside a container with the cgroups + `--read-only` flags from arch §11.2
- [ ] Output streams via NATS JetStream (or Redis Streams) with `seq` monotonic
- [ ] Killing the Gateway mid-run: daemon continues, buffers to disk, replays
      on reconnect (verifies partial N2)
- [ ] **T2 partial pass**: kill Gateway → node completes run, replays events
- [ ] **S1 enforced**: no `--dangerously-skip-permissions` flag passes lint

### §F1.3 Deliverables

#### Files / Modules created

| Path | Purpose |
|---|---|
| `node-daemon/daemon.mjs` | Outbound WSS tunnel + reconnect + backoff + jitter |
| `node-daemon/interceptors/wrapper.mjs` | Spawn wrapper for closed engines (arch §14) |
| `node-daemon/container.mjs` | Docker spawn with all arch §11.2 flags |
| `node-daemon/event_buffer.mjs` | 200MB ring buffer to disk (arch §11.1) |
| `docker/Dockerfile.aegis-worker` | Multi-stage, `tini` PID 1 (arch §11.3) |
| `deploy/ansible/node-setup.yml` | One-command node provisioning |
| `tests/integration/container_isolation_test.mjs` | Verify cgroups applied |
| `tests/lint/no_dangerous_flags.sh` | S1 |
| `tests/chaos/gateway_kill_test.mjs` | T2 |

#### Configuration

- `AEGIS_GATEWAY_WSS_URL` (e.g., `wss://gateway.internal/aegis/v1/tunnel`)
- `AEGIS_NODE_ID` (e.g., `node_sg_01`)
- `AEGIS_NODE_TOKEN` (issued by Gateway; bootstrap in F2, static placeholder here)
- `AEGIS_WORKSPACE_MOUNTS` (e.g., `/var/data/workspaces:/app/workspaces:rw`)

### §F1.4 Implementation Notes

- **Tunnel library**: `ws` (Node) on client; `nhooyr.io/websocket` (Go) on server side in F2.
- **Container security flags** (exact):
  ```
  --cpus=3.5 --memory=6g --memory-swap=6g
  --pids-limit=512
  --user 10001:10001
  --cap-drop=ALL --security-opt no-new-privileges
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=512m
  --network aegis_egress   # created in F3
  ```
- **Wrapper interceptor** is the **only** interceptor in F1. Proxy and Hook
  interceptors come in F7.
- **Event bus**: NATS JetStream preferred (arch §1); for F1 a single-node
  NATS server is sufficient. Redis Streams acceptable fallback.
- **Test fixture agent**: ship a stub `mock-agent.mjs` that prints "hello"
  every 100ms so container/egress tests don't need a real LLM key.

### §F1.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `container_isolation_test.mjs` | integration | cgroups CPU/RAM limits actually applied |
| `gateway_kill_test.mjs` | chaos (T2) | daemon survives Gateway outage, replays buffered events |
| `event_seq_monotonic_test.mjs` | integration | `seq` strictly increases per run_id |
| `no_dangerous_flags.sh` | lint | S1 |
| `no_root_user_test.mjs` | integration | container user is 10001, not 0 |

### §F1.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| NATS JetStream ops complexity in fresh cluster | F1 uses single-node NATS; cluster comes in F9 |
| Docker-in-Docker (DinD) needed for CI | Use `docker:dind` GitHub Actions runner; document local dev needs |
| Node 22 vs Node 20 LTS | arch doc says 22; verify LTS package available in target distro (Ubuntu 22.04, 24.04) |

### §F1.7 Out of Scope

- No Gateway yet (F2)
- No worktree management (F8)
- No interceptors beyond wrapper (F7)
- No approval (F5)
- No metrics emission (F2)

---

## §F2 Phase F2 — Gateway Core (Go)

**Duration:** 3 weeks (L1 and L2)
**Demo:** `curl -N https://gateway.local/api/v1/runs/{id}/events` streams
agent output after a POST `/api/v1/runs`. Disconnect/reconnect resumes from
last `seq` via `Last-Event-ID`.

### §F2.1 Goal

Stand up the **Control Plane** primitive: a Go-based Gateway that accepts
dispatch requests, queues them, hands them to Node Daemons, and streams events
back via SSE with resume support.

### §F2.2 Acceptance Criteria

- [ ] `POST /api/v1/runs` returns `run_id` (L2 also enforces idempotency per §8.1)
- [ ] `GET /api/v1/runs/{id}/events` SSE stream with `id: <seq>` headers
- [ ] Kill network mid-stream → reconnect with `Last-Event-ID: <seq>` → replay from `seq+1`
- [ ] **T2 full pass**: Gateway kill mid-run → node completes, events replay on restart
- [ ] **T3 partial pass**: kill node → Gateway emits `run.orphaned` after 30s
- [ ] **S3 enforced**: every endpoint except `/healthz` requires auth (placeholder auth OK in F2; real auth in F3)

### §F2.3 Deliverables

#### Files / Modules created

| Path | Purpose |
|---|---|
| `cmd/gateway/main.go` | Entry point |
| `internal/config/config.go` | Env loading, node list, workspace mode |
| `internal/router/http_router.go` | Go Fiber v3 routes |
| `internal/router/lane_classifier.go` | Auto-profile (arch §7.1) |
| `internal/identity/principal.go` | Principal types (generated + thin wrapper) |
| `internal/authz/feature_flags.go` | Layer 1, in-memory cache; Redis cache comes F3 |
| `internal/cluster/node_registry.go` | Presence tracking via daemon heartbeats |
| `internal/cluster/dispatcher.go` | Least-connection + capability filter |
| `internal/queue/scheduler.go` | Asynq on Redis 7, P0/P1/P2 |
| `internal/stream/sse.go` | SSE flusher, `Last-Event-ID` resume |
| `internal/stream/backpressure.go` | 2MB/2000-event buffer + collapse (arch §8.3) |
| `internal/metrics/prometheus.go` | 17 metrics scaffolding |
| `docker/Dockerfile.gateway` | Multi-stage, ~25MB binary |
| `docker/docker-compose.yml` | Gateway + Redis + NATS + PostgreSQL + MinIO |
| `tests/integration/dispatch_resume_test.go` | T2 full + T3 partial |
| `tests/authz/anonymous_blocked_test.go` | S3 |
| `tests/lint/no_cors_wildcard.sh` | S2 |

#### Configuration

- `AEGIS_GATEWAY_HTTP_ADDR` (`:8443`)
- `AEGIS_REDIS_ADDR` (`host:port`, KHÔNG phải URL - xem docs/operations/runbook.md §3)
- `AEGIS_NATS_URL`
- `AEGIS_NODE_REGISTRY` (initial static list of node IDs)

#### Schema / Migration

- None yet (audit comes F3; knowledge comes F10). F2 uses Redis only.

### §F2.4 Implementation Notes

- **Gateway entrypoint order on startup**: load config → connect Redis →
  connect NATS → load feature flags cache → start HTTP → register with bus →
  start `/healthz` early (before auth, before everything else)
- **`/healthz` content**: returns `200 OK` with body `{"status":"ok"}` only.
  No binary path, no session count, no version (S3 hygiene).
- **Lane classifier** uses keyword match on the prompt against
  `internal/router/lane_keywords.json` (built from Skill Library over time).
  No LLM call in classification (arch §7.1 explicit).
- **SSE `Last-Event-ID`**: pull from NATS JetStream by `(subject, seq_start)`
  cursor; if seq is past retention → return `run.resync` event with snapshot.
- **Backpressure collapse**: implement `run.output.collapsed` event that
  replaces N events with a single event carrying `{skipped_bytes, tail}`.

### §F2.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `dispatch_resume_test.go` | integration | T2 (full), T3 (partial) |
| `anonymous_blocked_test.go` | authz | S3 — every non-`/healthz` returns 401/403 without token |
| `no_cors_wildcard.sh` | lint | S2 — grep for `*` in CORS config |
| `lane_classifier_test.go` | unit | keyword classifier doesn't call LLM (mock + assert) |
| `backpressure_collapse_test.go` | unit | collapse at 2MB / 2000 events, control events never collapsed |
| `idempotency_test.go` | integration | same key → same `run_id` (preview; full table in F6) |

### §F2.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| Go Fiber v3 vs Chi decision | arch §24.1 says "Fiber v3 / Chi". Pick Fiber v3 (more idiomatic SSE). Document the choice in ADR. |
| Goroutine memory under 50k-person load not yet measured | F11 load test; F2 only tests correctness |
| NATS JetStream retention tuning unknown | Default 7 days; revisit after F9 capacity test |

### §F2.7 Out of Scope

- mTLS, OIDC (F3)
- Fair-share scheduler (F9)
- MCP server surface (F6)
- Approval (F5)
- Capability tokens (F6)
- Profile A/B executors (F4/F8)

---

## §F3 Phase F3 — Security Baseline (mTLS, OIDC, Audit Ledger)

**Duration:** 2.5 weeks (L2; 2 weeks L1)
**Demo:** Unauthenticated request returns 401. Real OIDC login works end-to-end.
Audit ledger entry written for every authenticated action.

### §F3.1 Goal

Make the platform **safe to leave running unattended**. Identity, transport
encryption, immutable audit, and the security lint checks all in place.

### §F3.2 Acceptance Criteria

- [ ] **S2/S3/S5/S6/S10 enforced in CI** (per §1.3 of this spec)
- [ ] **T7 enforced**: every audit row has `authority_chain` reaching exactly one `usr_*`
- [ ] Human can log in via OIDC, get JWT, call `/api/v1/nodes` and see real data
- [ ] Node daemon authenticates Gateway via mTLS; revocation works
- [ ] Audit row from one year ago is byte-identical to its hash-chained state (WORM check)

### §F3.3 Deliverables

#### Files / Modules created

| Path | Purpose |
|---|---|
| `internal/identity/authority_chain.go` | N5 chain tracking |
| `internal/authz/intersect.go` | D0 enforcement (also F6; identity primitives here) |
| `internal/audit/ledger.go` | Append-only, hash chain |
| `migrations/0001_audit_ledger.sql` | Table + grants + triggers blocking UPDATE/DELETE |
| `migrations/0002_principals_flags.sql` | principal + flag tables; IdP sync target |
| `tests/audit/immutable_test.go` | S6 |
| `tests/audit/authority_chain_test.go` | T7 |
| `tests/audit/full_chain_test.go` | S10 |
| `tests/network/egress_allowlist_test.go` | S5 |
| `cmd/aegis-cli/main.go` | `aegis audit verify` subcommand (verify hash chain) |

#### Refactor (this phase removes technical debt)

- `scripts/qoder_bridge_server.mjs` → **must be refactored or deleted** before
  F3 ships. Arch §20.2 explicitly calls this out: it has CORS `*`, no auth, and
  `--dangerously-skip-permissions`. Either port its functionality into the
  Node Daemon (F1/F7) or replace with a thin HTTP → tunnel adapter.

### §F3.4 Implementation Notes

- **mTLS between Gateway and Node**: Gateway holds CA; each Node cert pinned
  to `node_id`. Cert rotation: 30 days; revocation list pushed to Gateway.
- **OIDC library**: `coreos/go-oidc/v3` + `golang-jwt/jwt/v5`. JWKS URL
  configurable per workspace.
- **Audit hash chain**: each row contains `prev_hash` = SHA-256 of previous
  row's serialized form. Genesis row hash = `0x00..00`. Verification: load
  rows in order, recompute chain, assert matches.
- **Audit trigger**: PostgreSQL `BEFORE UPDATE OR DELETE ON audit_ledger`
  trigger that raises exception. Plus grant `UPDATE, DELETE` to `none`.
- **Egress allowlist**: implemented as iptables rules in node-setup Ansible
  playbook. Default allow: gateway, git server, LLM endpoint (per workspace
  mode from arch §0.5), package registry.

### §F3.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `immutable_test.go` | SQL | UPDATE / DELETE blocked at DB level |
| `authority_chain_test.go` | integration | T7 — every audit row traceable to one human |
| `full_chain_test.go` | SQL + unit | S10 — chain field present, not just `principal_id` |
| `egress_allowlist_test.go` | network | non-allowlisted DNS resolution returns NXDOMAIN |
| `mtls_node_auth_test.go` | integration | Node without cert rejected; revoked cert rejected |
| `audit_verify_cli_test.go` | CLI | `aegis audit verify` passes on clean ledger, fails on tampered row |

### §F3.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| OIDC provider differences (Azure AD vs Okta vs Keycloak) | Identity Adapter abstraction deferred to F3b/L2-track; F3 ships with one provider (Keycloak) for dogfood |
| Existing prod scripts with `--dangerously-skip-permissions` | The `qoder_bridge_server.mjs` refactor is **non-negotiable** before F3 ships (S1) |
| Hash chain performance under load | Benchmark at 1k rows/s; switch to Merkle tree if needed (deferred to F11) |

### §F3.7 Out of Scope

- IdP sync (deferred to F3b for L2)
- Approval (F5)
- Capability tokens (F6)
- Admin Console (F5b)

---

## §F3b Phase F3b — Bootstrap / Installer (L2 add)

**Duration:** 1 week (L2 only)
**Demo:** Fresh VM with PostgreSQL + Redis + MinIO + NATS → `aegis init` →
admin can log in to Admin Console at the printed URL, register the first node.

### §F3b.1 Goal

Make the platform **installable from zero** on a fresh VM. Answer "who creates
the first tenant?" — `aegis init` does.

### §F3b.2 Acceptance Criteria

- [ ] `aegis init` is **idempotent**: re-running on installed system prints "already initialized" and exits 0
- [ ] First run creates: tenant, workspace (asks LLM mode from arch §0.5 — no default), local admin user with one-time password
- [ ] Bootstrap token printed once, TTL 1 hour, single use
- [ ] All actions in init ghi vào `audit_ledger` (N5 from second zero)
- [ ] Health check at end prints Admin Console URL

### §F3b.3 Deliverables

| Path | Purpose |
|---|---|
| `cmd/aegis-cli/main.go` (extend) | `aegis init` subcommand |
| `cmd/aegis-cli/init.go` | Init logic |
| `internal/bootstrap/init.go` | 7-step flow from arch §27.5 |
| `tests/integration/init_idempotent_test.go` | Re-run returns "already initialized" |
| `tests/integration/init_audit_test.go` | Every step writes an audit row |

### §F3b.4 Implementation Notes

- **Pre-flight check** (step 1): connect to PostgreSQL, Redis, MinIO, NATS;
  fail with clear error if any unreachable.
- **One-time password**: print to stdout, require change on first login.
- **Bootstrap token**: JWT signed with Gateway's Ed25519 key, claims:
  `purpose=node_register, workspace_id, exp=+1h, jti=<random>`.
- **No default LLM mode**: prompt explicitly; default answer is "abort if
  not specified".

---

## §F4 Phase F4 — Profile A (Business Ops) + DataSource/Pack Split

**Duration:** 4.5 weeks (L2; 3 weeks L1)
**Demo:** Real business user (kế toán / Trưởng phòng KD) types "xuất báo cáo
chấm công tháng 8/2026 chi nhánh HCM" → HTML report rendered, linked from
Admin Console, downloadable.

### §F4.1 Goal

Deliver the **first usable value**: business users get self-service reports
without touching code, on data they don't write to. Enforce the Core/Pack split
(arch §27.2) so the platform can be installed elsewhere.

### §F4.2 Acceptance Criteria

- [ ] User query → Skill Library match (score ≥ threshold) → script runs in sandbox → HTML report delivered
- [ ] User query → no Skill match → agent reads DB schema → writes new script → registers as skill
- [ ] **N6 / T9 still enforced**: AEGIS core has zero org-specific names; `packs/super_app/` holds all org-specific scripts and roles
- [ ] **S7-style**: read-only enforced at 3 layers (role + `default_transaction_read_only` + physical replica) — verified by attempting to `INSERT` via the connector, expect failure
- [ ] Skill Pack `super_app` installable from tarball; signing check enforced
- [ ] Profile A runs on real production data of super_app (dogfood)

### §F4.3 Deliverables

#### Files / Modules created

| Path | Purpose |
|---|---|
| `cmd/opsrunner/main.go` | Go supervisor for Python subprocess pool |
| `node-daemon/executors/business_ops.mjs` | Profile A executor on Daemon side |
| `ops-scripts/` (deprecated) → `packs/super_app/skills/` | Migration of existing scripts into pack |
| `packs/super_app/pack.json` | Pack manifest |
| `packs/super_app/roles.json` | Role → flag mapping for super_app |
| `packs/super_app/skills/monthly_operations.py` | Example skill with `argTemplate` |
| `internal/knowledge/skill_registry.go` | Skill Library API |
| `internal/datasource/connector.go` | DataSource connector interface (arch §27.3) |
| `internal/datasource/postgres_connector.go` | PG implementation |
| `migrations/0003_agent_memory_hub.sql` | (skeleton; full data comes F10) |
| `tests/integration/profile_a_skill_match_test.go` | Skill Library hit path |
| `tests/integration/profile_a_readonly_enforced_test.go` | 3-layer enforcement |
| `tests/integration/pack_install_test.go` | Signed pack installs; unsigned fails without dev flag |

#### Schema / Migration

- Skill Library table: `agent_skills` (workspace_id, skill_id, arg_template, success_count, signature)
- DataSource registry table: `agent_datasources` (workspace_id, kind, connection_ref, enforcement, schema_hint)

#### Configuration

- `AEGIS_SKILL_PACK_PATH` (default `/var/lib/aegis/packs`)
- `AEGIS_PACK_TRUST_MODE` (`signed-only` | `signed-with-dev-override`)

### §F4.4 Implementation Notes

- **Skill matching**: keyword + argTemplate similarity (cosine over arg names).
  Threshold ≥ 0.78. Below → fall through to agent script generation.
- **DataSource connector contract** (5 conditions from arch §27.3):
  - C1: verified at registration AND every restart that role is `SELECT`-only
    and connection points to physical replica (`SELECT pg_is_in_recovery()`)
  - C2: per-query statement_timeout
  - C3: credential lint at registration (no env vars / inline strings)
  - C4: schema_hint injected into Step 0 (F10)
  - C5: any change to datasource = destructive, requires human approval
- **Sandbox** (arch §12.3): 256MB RAM, 30s statement_timeout, 1M rows max,
  20MB HTML max, 60s wall clock. Container with same flags as Profile B.
- **Skill registration after success**: a skill becomes "registered" only
  after the agent's Python script produced valid output on real data at least
  once. `success_count` increments; below 3, skill stays in "candidate" state.

### §F4.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `profile_a_skill_match_test.go` | integration | Skill hit → script runs → HTML produced |
| `profile_a_readonly_enforced_test.go` | integration | 3 layers: attempted INSERT fails |
| `pack_install_test.go` | integration | Signed pack installs; tampered signature rejected |
| `skill_threshold_test.go` | unit | Score < threshold → fall through to generation |
| `sandbox_resource_limits_test.py` | integration | 256MB enforced, 60s timeout enforced |
| `pack_schema_hint_test.go` | integration | Agent cannot see tables outside `schema_hint` |

### §F4.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| Existing `ops-scripts/` directory with org-specific names breaks T9 | **Pre-F4 spike** (1–2 days): move all org-specific scripts into `packs/super_app/`, rename tokens to be generic |
| Physical replica setup adds ops complexity | Document in `docs/runbooks/postgres_replica.md`; ship with Ansible playbook |
| HTML report quality below business user bar | Iterate with 2–3 real users; treat as product feedback loop |

### §F4.7 Out of Scope

- Profile B (F8)
- Approval (F5)
- MCP for agents (F6)

---

## §F5 Phase F5 — Approval & HITL

**Duration:** 2 weeks (L1 and L2)
**Demo:** A Profile B test run attempts `git push` → request appears in Slack/
email with `approval_id` only → human clicks link → sees full command +
`authority_chain` → types confirm string → approves → agent pushes.

### §F5.1 Goal

Implement the **Human-in-the-Loop** protocol that makes dangerous actions safe.
This is N3, N4, N5 meeting in one critical surface.

### §F5.2 Acceptance Criteria

- [ ] **A1–A10 all enforced** (per §9.4 of arch + §1.3 of this spec)
- [ ] **`aegis_approve`/`aegis_delegate`/`aegis_suspend` not in MCP schema** (S11)
- [ ] Approval timeout 120s: undecided → fail-closed, command not executed (N3)
- [ ] Approval timeout 24h: safe-abort, worktree cleaned, audit row written
- [ ] `decided_by != initiated_by` and `decided_by` not in `authority_chain` of the requestor (A8)

### §F5.3 Deliverables

| Path | Purpose |
|---|---|
| `internal/approval/broker.go` | Issue, decide, expire approvals |
| `internal/approval/signer.go` | Ed25519 sign/verify on Gateway → Node approval messages |
| `node-daemon/approval_verifier.mjs` | Node-side hash recheck before execution |
| `tests/approval/destructive_confirm_test.go` | S4 — destructive requires typed confirm string |
| `tests/approval/a1_a10_test.go` | All 10 invariants in CI |
| `tests/authz/agent_approve_denied_test.go` | S7 — agent principal cannot approve destructive |

### §F5.4 Implementation Notes

- **command_hash = SHA-256 of canonical JSON of command** (sorted keys, no
  whitespace). Both Gateway and Node compute same hash.
- **nonce**: 16 random bytes, base64url. Stored in `approvals` table with TTL.
- **Notification channels**: Slack webhook (config), Telegram bot (config),
  email (SMTP config). At least one MUST be configured; cluster-wide setting.
- **Approval UI**: shipped as part of Admin Console in F5b (L2). For L1, plain
  email/Slack deep-link to a minimal HTML page that calls `decide` endpoint.
- **Safe abort**: when 24h timer fires, run state transitions to `safe_aborted`,
  worktree `git worktree remove --force`, audit row with `outcome=safe_abort`.

### §F5.5 Tests

| Test | Type | Verifies |
|---|---|---|
| `a1_a10_test.go` (parameterized) | integration | all 10 invariants |
| `destructive_confirm_test.go` | integration | confirm string mismatch → reject |
| `agent_approve_denied_test.go` | authz | Agent principal gets 403 on `decide` for any risk ≥ `write.shared` |
| `approval_timeout_test.go` | integration | 120s no-decision → fail-closed; 24h → safe-abort |

### §F5.6 Risks & Dependencies

| Risk | Mitigation |
|---|---|
| Approval UI not yet built (F5b) | F5 ships with minimal HTML page acceptable for internal; F5b replaces |
| Notification channel reliability (Slack downtime) | At least 2 channels required at install time; both must be healthy for `init` to succeed |

---

## §F5b Phase F5b — Admin Console (L2 add)

**Duration:** 3 weeks (L2 only)
**Demo:** All 6 screens working end-to-end against a real running cluster.

### §F5b.1 Goal

Ship the **minimal UI** that makes AEGIS usable from a browser without needing
a super_app frontend. Headless API is the contract, but UI is the user surface.

### §F5b.2 Acceptance Criteria

- [ ] All 6 screens from arch §27.7 implemented
- [ ] Screen 1 (Approvals queue) shows `authority_chain` and the exact signed command string (A10 + A2)
- [ ] Screen 3 (Principals & Flags) has working `suspend` button — **kill switch S12 verifiable**
- [ ] All admin endpoints require `agent.admin.console` flag
- [ ] Admin Console itself does NOT count as an "app" — it's a packaged static SPA shipped with Gateway

### §F5b.3 Deliverables

| Path | Purpose |
|---|---|
| `admin-console/package.json` | Vite + React + TypeScript scaffold |
| `admin-console/src/approvals/` | Screen 1 |
| `admin-console/src/runs/` | Screen 2 |
| `admin-console/src/principals/` | Screen 3 |
| `admin-console/src/workspaces/` | Screen 4 |
| `admin-console/src/nodes/` | Screen 5 |
| `admin-console/src/audit/` | Screen 6 |
| `internal/authz/admin_gate.go` | `agent.admin.console` flag enforcement |
| `docker/Dockerfile.admin-console` | Multi-stage Vite build → static files served by Gateway |

### §F5b.4 Implementation Notes

- **API client**: generated from same JSON Schemas as backend (schemas/gen/ts/)
- **Auth**: same OIDC as users; no separate login
- **Real-time updates**: SSE subscriptions on `/api/v1/approvals/stream` and `/api/v1/runs/{id}/events`
- **Suspend button**: one click → modal → typed confirm → POST `/principals/{id}/suspend`

---

## §F6 Phase F6 — Agent Control Surface (MCP + Capability Tokens)

**Duration:** 2.5 weeks (L1 and L2)
**Demo:** Agent A dispatches Agent B via `aegis_dispatch` MCP tool; B runs on
another node; A awaits result via `aegis_await` (long-poll); recursion limit
hits on third nested dispatch.

### §F6.1 Goal

Open the **agent-to-agent control surface** safely. Capability tokens, MCP
server, budget enforcement, cycle detection.

### §F6.2 Acceptance Criteria

- [ ] **A7, S7 enforced**: agent principal cannot approve risk ≥ `write.shared` (test in CI)
- [ ] **S8 enforced**: every `RunResult` wrapped in `<aegis-untrusted-output>`; verified in CI
- [ ] **S11 enforced**: `aegis_approve/delegate/suspend` not in MCP schema (grep)
- [ ] **D0 enforced**: revoke human flag → all derived tokens lose same flag at next request
- [ ] **D1–D3 enforced**: token issuance only attenuates; depth decreases; budget shared
- [ ] **T5, T6 enforced**: cycle detected → reject; human suspend → all agent runs SIGINT < 5s
- [ ] Budget `task.budget.exceeded` at 100% blocks new dispatch but lets running tasks finish

### §F6.3 Deliverables

| Path | Purpose |
|---|---|
| `internal/identity/capability_token.go` | Issue, verify, attenuate |
| `internal/authz/intersect.go` | D0 — token ∩ flag at request time |
| `internal/budget/task_budget.go` | Per-task budget, 80%/100% thresholds |
| `internal/budget/cycle_detector.go` | (node_id, engine, normalize(prompt)) hash → reject on 3rd |
| `internal/router/mcp_server.go` | MCP server, 8 tools (3 hidden from schema) |
| `tests/authz/attenuation_property_test.go` | S9 — property-based test |
| `tests/authz/agent_approve_denied_test.go` | S7 |
| `tests/authz/delegation_cycle_test.go` | T5 |
| `tests/authz/suspend_test.go` | T6 |
| `tests/trust/untrusted_wrap_test.go` | S8 |
| `tests/lint/mcp_schema_clean.sh` | S11 |

### §F6.4 Implementation Notes

- **MCP transport**: HTTP+SSE (per arch §10.1)
- **Token TTL**: max 24h, configurable per workspace
- **Budget shared per `task_id`** (D3): even if 5 agents in subtree, all draw
  from one budget. Implementation: `task_budget.spent` row in DB, lock per task.
- **Cycle hash**: SHA-256 of `(node_id, engine, normalize(prompt))` where
  normalize = lowercase + collapse whitespace + remove filler words. Stored
  per `task_id` in Redis; reject on 3rd occurrence.
- **`<aegis-untrusted-output>` wrapper**: applied at the boundary where the
  `RunResult` is serialized for agent consumption. Never applied for human
  consumers (they see clean text).

---

## §F7 Phase F7 — Proxy / Hook Interceptors

**Duration:** 2 weeks (L1 and L2)
**Demo:** Run Profile B with Claude Code (OAuth) on a real task; HookInterceptor
injects context; **`aegis.prompt_cache.hit_rate` does not regress** vs baseline
(F0). Run DeepSeek/Codex via ProxyInterceptor; `can_inject=true` is honored.

### §F7.1 Goal

Support more engines without losing prompt cache efficiency or `can_inject`
capability. Hook for OAuth-locked engines (Claude Code).

### §F7.2 Acceptance Criteria

- [ ] **§14.1 of arch enforced**: context injected at end of last user message,
  NOT in system prompt. Verified by hook spy in test.
- [ ] **`prompt_cache.hit_rate` baseline not regressed** (within 5% statistical noise)
- [ ] Claude Code OAuth path: `UserPromptSubmit` hook fires; `Stop` hook fires
- [ ] DeepSeek/Codex/QoderCLI/OpenCode: `OPENAI_BASE_URL` proxy intercepts

### §F7.3 Deliverables

| Path | Purpose |
|---|---|
| `node-daemon/interceptors/proxy.mjs` | `OPENAI_BASE_URL` / `ANTHROPIC_BASE_URL` proxy |
| `node-daemon/interceptors/hook.mjs` | Claude Code OAuth `UserPromptSubmit` / `Stop` hooks |
| `tests/integration/interceptor_matrix_test.mjs` | One test per engine strategy |
| `tests/integration/prompt_cache_invariant_test.mjs` | Verify injection point is end of last user message |

### §F7.4 Implementation Notes

- **Proxy interceptor** is a local HTTP server in container; CLI sets
  `OPENAI_BASE_URL=http://localhost:8080/proxy`. Logs all requests/responses
  as `TurnEvent` to bus.
- **Hook interceptor** spawns the CLI with `--hooks <path>` flag pointing to
  a Node script that calls back into AEGIS.
- **Wrapper interceptor** (F1) remains for closed engines; new engines added
  by configuration in `packs/<engine>.json`.

---

## §F8 Phase F8 — Profile B (SDLC Factory)

**Duration:** 3.5 weeks (L1 and L2)
**Demo:** Real Linear bug ticket → Profile B creates draft PR with passing
tests; `git push` happens only after human approval; PR links back to run_id.

### §F8.1 Goal

Complete the **second value stream**: agents that fix code, run tests, and
produce merge-ready PRs. All gated by approval (F5).

### §F8.2 Acceptance Criteria

- [ ] 6 stages from arch §13.1 all runnable end-to-end
- [ ] **Plan Approval Gate** at stage 3 holds for P0 tasks
- [ ] Coding loop **stops at 3 iterations**; vòng 4+ rejected (arch §13.2)
- [ ] Worktree created as **sibling** (not nested in repo) per arch §13.3
- [ ] Lease uses CAS (`kv.create`), not check-then-set (arch §13.4)
- [ ] **T2 fully pass**: kill Gateway → in-flight Profile B run completes and uploads artifact

### §F8.3 Deliverables

| Path | Purpose |
|---|---|
| `node-daemon/executors/sdlc.mjs` | 6-stage orchestrator |
| `node-daemon/worktree.mjs` | Worktree lifecycle |
| `node-daemon/lease.mjs` | CAS-based lease |
| `packs/super_app/adapters/linear.webhook.json` | Linear webhook adapter |
| `tests/integration/profile_b_e2e_test.mjs` | Full SDLC loop |
| `tests/integration/three_iteration_cap_test.mjs` | Loop stops at 3 |
| `tests/integration/worktree_sibling_test.mjs` | Worktree path is sibling, not nested |
| `tests/integration/lease_cas_test.mjs` | Two concurrent attempts; only one wins |

### §F8.4 Implementation Notes

- **Blast Radius** stage uses Code-Graph index (arch §13.1 stage 2). Code-Graph
  data is built by an external tool (gitnexus) — F8 reads its output via a
  connector, not builds its own.
- **Plan Approval Gate**: for `priority=P0`, generate `implementation_plan.md`
  and stop; human approves via Admin Console screen 1 (or email link).
- **3-iteration cap**: the loop variable is local; budget cap (F6) is the
  outer ceiling; whichever hits first wins.

---

## §F9 Phase F9 — Fair-Share + Standby Tiering + Capacity Test

**Duration:** 2 weeks (L1 and L2)
**Demo:** 3 depts send 500 tasks/hour each simultaneously → no dept starved
(`aegis.fairshare.wait_time.p99 < 15m`); standby nodes wake in 1s when queue
depth crosses threshold.

### §F9.1 Goal

Make the platform **fair at scale** and **cost-efficient at idle**. Fair-share
prevents one dept/user from monopolizing; standby tiering saves compute during
low traffic.

### §F9.2 Acceptance Criteria

- [ ] Round-robin between depts verified in CI with synthetic load
- [ ] Starvation prevented: `wait_time.p99 < 15m` even with 1 dept flooding
- [ ] Standby nodes wake on queue depth signal; put back to sleep after 10m idle
- [ ] Hysteresis verified: no flapping (10m cooldown after DRAINING)
- [ ] **T9 still passes** (no org names appear in standby controller code)

### §F9.3 Deliverables

| Path | Purpose |
|---|---|
| `internal/queue/fair_share.go` | 2-level round-robin (dept → principal) |
| `internal/cluster/standby_controller.go` | Tiering + hysteresis |
| `deploy/terraform/` (optional) | Cloud-agnostic provisioning |
| `tests/integration/fair_share_test.go` | Round-robin under synthetic 3-dept load |
| `tests/integration/standby_tiering_test.go` | Wake/sleep cycle |

### §F9.4 Implementation Notes

- **Round-robin weight**: configurable per `dept_id`; default equal weight.
- **Standby signal**: published via NATS subject `aegis.v1.<workspace>.control.standby`.
- **Hysteresis thresholds**:
  - Wake: queue depth 4–8 (add 1 node), 8+ (add 2nd)
  - Sleep: queue depth 0 sustained for 10 minutes → DRAINING → STANDBY
  - Cooldown: 2 minutes after DRAINING before next wake possible
- **Capacity test** at end of F9: 3 depts × 500 tasks/hour × 8 hours
  sustained. Verify SLOs hold.

---

## §F10 Phase F10 — Knowledge Plane

**Duration:** 3 weeks (L1 and L2)
**Demo:** Kill the Knowledge Plane (`AEGIS_KNOWLEDGE=off`) → all existing
tests pass (T1); turn it back on → Step 0 retrieves within 150ms deadline for
95% of Profile A queries.

### §F10.1 Goal

Add the **pluggable Memory subsystem** without making it the critical path.
Default to `NoopMemoryProvider`; ensure `pgvector` provider is opt-in and
fail-open.

### §F10.2 Acceptance Criteria

- [ ] **T1 enforced**: kill Knowledge → all integration tests still pass
- [ ] **`retrieve` deadline 150ms** (Fast/Ops) / 400ms (Slow) enforced and measured
- [ ] Circuit breaker: 5 consecutive failures → open 60s
- [ ] Kill switch `AEGIS_KNOWLEDGE=off` honored without restart
- [ ] Auto-compounding writes only when 3 conditions met (arch §18.1)
- [ ] Redactor blocks PII at write path (verifies PII list from arch §19.1)

### §F10.3 Deliverables

| Path | Purpose |
|---|---|
| `internal/knowledge/provider.go` | Interface |
| `internal/knowledge/noop_provider.go` | DEFAULT |
| `internal/knowledge/pg_provider.go` | pgvector implementation |
| `internal/knowledge/grounding.go` | Step 0 + deadline |
| `internal/knowledge/redactor.go` | Write-path redaction |
| `migrations/0004_knowledge_records.sql` | pgvector schema |
| `tests/chaos/knowledge_down_test.go` | T1 |
| `tests/integration/redaction_pii_test.go` | PII redaction |
| `tests/integration/auto_compound_test.go` | 3-condition gating |

### §F10.4 Implementation Notes

- **Vector index**: pgvector HNSW, dimensions = embedding model size (default 1536).
- **Embedding model**: configurable per workspace; default to text-embedding-3-small
  for cloud mode; sovereign mode requires local embedding model.
- **Decay formula** (arch §19.3): `confidence *= exp(-λ * days_since_observed) *
  exp(-μ * commits_since)`. Default λ = 0.005, μ = 0.05.
- **Mermaid Symbolic Memory** (arch §18.2): enable only for log types where
  `aegis.symbolic.compression_ratio > 1.5` in 24h pilot.

---

## §F11 Phase F11 — Observability + Chaos (full matrix)

**Duration:** 2 weeks (L1 and L2)
**Demo:** Run the full §21 failure matrix as automated chaos tests; Grafana
dashboard live; alert rules fire on simulated breaches.

### §F11.1 Goal

Make the platform **operable in production**. Every row in arch §21 has an
automated test. Every metric in §22 has a dashboard. Every alert has a runbook.

### §F11.2 Acceptance Criteria

- [ ] Every row in §21 of arch has an automated chaos test
- [ ] Every metric in §22 of arch has a Grafana panel
- [ ] Every alert rule from §1.4 of this spec fires on synthetic breach
- [ ] **T2 fully pass** at scale (50k-person load test, scaled-down in CI)
- [ ] Runbook per alert in `docs/runbooks/`

### §F11.3 Deliverables

| Path | Purpose |
|---|---|
| `deploy/grafana/aegis-slo.json` | SLO dashboard |
| `deploy/prometheus/alerts.yaml` | Alert rules from §1.4 |
| `tests/chaos/` (extend) | One test per §21 row |
| `docs/runbooks/*.md` | One runbook per alert |
| `tests/load/loadtest.go` | k6 or vegeta scenario for 50k-person scaled-down |

### §F11.4 Implementation Notes

- **Chaos tests** use Toxiproxy for network failures, stop/start for process
  failures, kill signals for daemon failures.
- **Load test**: 50k-person model is 1500 concurrent tasks at peak; CI uses
  scaled-down 150 concurrent tasks for 5 minutes.
- **Runbook template**:
  - Alert name
  - What it means
  - First 3 things to check
  - How to mitigate
  - How to page

---

## §A Appendix A — Test Specifications (T1–T9 + new)

For each enforced test, this appendix gives the **failing scenario**, the
**passing invariant**, and the **automated test that proves it**.

### T1 — Knowledge Plane can die; Control/Execution still work

- **Failing scenario**: Knowledge Plane DB unreachable for 5 minutes.
- **Passing invariant**: dispatch, stream, approve, audit continue 100%.
- **Test**: `tests/chaos/knowledge_down_test.go` (F10)

### T2 — Gateway can die; nodes still complete runs

- **Failing scenario**: Gateway process killed mid-run.
- **Passing invariant**: in-flight run completes; events buffered to disk
  replay on Gateway restart.
- **Test**: `tests/chaos/gateway_kill_test.mjs` (F1 partial; F2 full)

### T3 — Node can die; Gateway surfaces `run.orphaned`

- **Failing scenario**: Node process killed mid-run.
- **Passing invariant**: within 30s, Gateway emits `run.orphaned` event; no
  client hangs.
- **Test**: `tests/chaos/node_kill_test.go` (F2)

### T4 — Agent principal cannot decide destructive approvals

- **Failing scenario**: Agent principal calls `POST /approvals/{id}/decide`
  on risk=destructive.
- **Passing invariant**: 403 in all configurations.
- **Test**: `tests/authz/agent_approve_denied_test.go` (F6)

### T5 — Delegation cycle / depth limit caught

- **Failing scenario**: Agent A dispatches B → B dispatches A (or depth > 3).
- **Passing invariant**: no run is created; `delegation.rejected` emitted.
- **Test**: `tests/authz/delegation_cycle_test.go` (F6)

### T6 — Human suspend on agent stops all agent runs < 5s

- **Failing scenario**: 10 runs of agent X running; human POSTs suspend.
- **Passing invariant**: all 10 receive SIGINT within 5s; new dispatches 403.
- **Test**: `tests/authz/suspend_test.go` (F6)

### T7 — Every audit row traceable to one human

- **Failing scenario**: random audit row inserted.
- **Passing invariant**: `authority_chain` reaches exactly one `usr_*`.
- **Test**: `tests/audit/authority_chain_test.go` (F3)

### T8 — Envelope forward-compat

- **Failing scenario**: consumer written for v1.0 receives envelope with
  v1.0 + new optional field.
- **Passing invariant**: consumer logs + ignores new field; does not crash.
- **Test**: `tests/integration/envelope_v1_v2_test.go` (F0)

### T9 — No org-specific names in core

- **Failing scenario**: PR adds file with `super_app`, `sd911`, etc. in
  `internal/`, `node-daemon/`, `cmd/`, `schemas/`.
- **Passing invariant**: CI fails the PR.
- **Test**: `tests/lint/no_org_names_in_core.sh` (F0, enforced every CI run)

### Tn+ — New tests introduced by this spec

| ID | Name | Phase | Verifies |
|---|---|---|---|
| T10 | Approval timeout fail-closed | F5 | §9.4 A5 + arch §21 |
| T11 | Attenuation only | F6 | §4.3 D1 (property test) |
| T12 | Budget shared per task_id | F6 | §4.3 D3 |
| T13 | Prompt cache not regressed by interceptor | F7 | §14.1 |
| T14 | Skill Library hit beats script generation | F4 | §12.1 |
| T15 | Profile A read-only at 3 layers | F4 | §12.2 |
| T16 | MCP schema does not expose approve tools | F6 | §10.1, S11 |
| T17 | Approval UI shows authority_chain | F5b | §9.4 A10 |

---

## §B Appendix B — Q1–Q12 Link Out

The 12 open questions in arch doc §26 are **not duplicated** here. They are
tracked in the team's Linear workspace under project `AEGIS / Decisions`.

Brief reminder of where each Q lands in this spec:

| Q | Topic | Where addressed |
|---|---|---|
| Q1 | Default LLM mode | §F3b (no default; explicit prompt at init) |
| Q2 | Self-host location/model | Out of scope (separate infra initiative) |
| Q3 | Cluster size phase 1 | §F9.4 capacity test |
| Q4 | Agent creates principals? | §F6 (No, in v1) |
| Q5 | USD vs token budget | §F6 (start with token, USD conversion deferred) |
| Q6 | Budget breach behavior | §F6 (stop + "request raise" button; no auto-raise) |
| Q7 | Agent interrupt human runs | §F6 (No; `interrupt.scope = own_subtree`) |
| Q8 | Identity source | §F3 (AEGIS table is truth) |
| Q9 | Data residency | §F3 (legal counsel before F4 ships) |
| Q10 | Ops ownership after ship | §F11 (decide before F9) |
| Q11 | Skill Pack arbitrary code | §F4 (Yes in v1; gated by `agent.packs.install`) |
| Q12 | L3 timing | §F11 (only if 3rd-party paying customer exists) |

---

## §C Appendix C — Cross-Reference Index

Every section in arch doc maps to the section(s) in this spec that
**operationalize** it. Used during implementation to find "where do I write
code for arch §X?".

| Arch § | Topic | Spec sections that operationalize |
|---|---|---|
| §0.1 Four standards | T9 enforcement | §1.1, §F0 |
| §0.2 Two subjects | MCP vs REST split | §F6 |
| §0.3 N1–N6 + T1–T9 | Invariants | §1.1, Appendix A |
| §0.4 Out of scope | (documented in arch) | — |
| §0.5 LLM mode | Bootstrap prompt | §F3b |
| §1 3-plane | Repo layout | §1.5 |
| §2 Two profiles | Profile A/B phases | §F4, §F8 |
| §3 ID model | Schema lock | §F0 |
| §5 Event envelope | T8 + gen | §F0, Appendix A |
| §6 Headless API | Routes | §F2 |
| §7 Gateway/lanes | Lane classifier | §F2 |
| §7.4 Standby | Tiering | §F9 |
| §8 Idempotency/resume | SSE | §F2 |
| §9 HITL | Broker | §F5 |
| §10 Agent surface | MCP | §F6 |
| §10.5 Budgets/recursion | Budget | §F6 |
| §11 Node/container | Daemon | §F1 |
| §12 Profile A | Ops runner | §F4 |
| §13 Profile B | SDLC | §F8 |
| §14 Interceptors | Matrix | §F7 |
| §14.1 Cache injection | T13 | §F7 |
| §15 Persistence | Volume mount | §F1, §F8 |
| §16 Knowledge | Provider | §F10 |
| §17 Step 0 | Deadline | §F10 |
| §18 Compounding | Auto-compound | §F10 |
| §19 Redaction/provenance | Redactor | §F10 |
| §20 Security | 12 rules | §F3, §F5, §F6 |
| §21 Failure modes | Chaos tests | §F11 |
| §22 Observability | Metrics + SLO | §1.4, §F11 |
| §23 Capacity | Load test | §F11 |
| §24 Tech stack | Stack choice | §1.5 |
| §25 Roadmap | Phase order | §F0–§F11 |
| §26 Open Q | (link out) | Appendix B |
| §27 L2 / Independent | Bootstrap, Pack, Admin | §F3b, §F4, §F5b |

---

## §D Appendix D — Risk Register

Concrete risks known at spec time. Updated each phase; do not delete resolved
risks (mark "mitigated YYYY-MM-DD" with link to PR).

| ID | Risk | Phase | Severity | Mitigation | Status |
|---|---|---|---|---|---|
| R1 | Existing `qoder_bridge_server.mjs` has CORS `*`, no auth, dangerous flag — must be refactored before F3 | F1→F3 | **Critical** | Refactor in F1 spike; delete or port to daemon by F3 gate | Open |
| R2 | T9 fails immediately because `scripts/enterprise/*.mjs` contain `super_app` etc. | F0 | **High** | Pre-F0 cleanup spike; rename tokens to generic; move org-specific bits to `packs/super_app/` | Open |
| R3 | NATS JetStream ops complexity | F1 | Medium | Single-node NATS in dev; cluster via F9 | Open |
| R4 | Goroutine memory under 50k-person load unmeasured | F2→F11 | Medium | Load test in F11; expect 8KB/stack realistic | Open |
| R5 | OIDC provider differences | F3 | Medium | Ship with Keycloak dogfood; Identity Adapter abstraction in F3b | Open |
| R6 | Existing prod `--dangerously-skip-permissions` flags | F1 | **High** | S1 lint enforced from F1 | Open |
| R7 | Approval UI needed for F5 to be usable | F5 | Medium | F5 ships minimal HTML; F5b replaces | Open |
| R8 | Notification channel reliability | F5 | Medium | Require 2 channels at install time | Open |
| R9 | Existing `ops-scripts/` directory org-specific | F4 | **High** | Pre-F4 spike to migrate into `packs/super_app/` | Open |
| R10 | Physical replica setup adds ops | F4 | Medium | Ansible playbook + runbook | Open |
| R11 | Codegen tooling unfamiliar | F0 | Low | `invopop/jsonschema` for Go (common); 1 day ramp | Open |
| R12 | Hash chain performance under load | F3 | Low | Benchmark in F3; Merkle tree fallback deferred to F11 | Open |
| R13 | Embedding model config per workspace | F10 | Low | Default text-embedding-3-small for cloud; sovereign needs local model | Open |
| R14 | Webhook idempotency for Linear/Jira | F8 | Medium | Linear has `delivery_id`; use as `idempotency_key` | Open |
| R15 | Cost of pgvector at scale | F10 | Medium | Quantization + HNSW; benchmark in F10 | Open |
| R16 | Docker-in-Docker in CI | F1 | Low | Use `docker:dind` runner; document local dev | Open |
| R17 | L1 → L2 decision reversal mid-build | F0 | Medium | Decision locked at F0; L1 fallback noted in §1.6 | Open |
| R18 | 36-week timeline assumes 2–3 engineers | All | Medium | If solo, expect 60+ weeks; plan accordingly | Open |

---

## §E Appendix E — Phase Timeline Summary

Compact view of phases with deliverable focus. Full detail per phase is in
the respective §Fx section.

| Phase | Weeks | Demo | Critical Tests |
|---|---|---|---|
| F0 | 1.5 | `make test` green; T8/T9 enforced | T8, T9 |
| F1 | 3 | Agent runs in container; streams events | T2 (partial), S1 |
| F2 | 3 | `curl` sees SSE; resume works | T2 (full), T3 (partial), S2, S3 |
| F3 | 2.5 | OIDC login works; audit immutable | S2, S3, S5, S6, S10, T7 |
| F3b | 1 | `aegis init` from zero | (L2 specific) |
| F4 | 4.5 | Business user xuất báo cáo thật | T9, T14, T15 |
| F5 | 2 | Human approves dangerous command | S4, S7 (partial), T10 |
| F5b | 3 | All 6 admin screens working | T17, S12 |
| F6 | 2.5 | Agent A dispatches B; recursion caught | S7, S8, S9, S11, T5, T6, T11, T12 |
| F7 | 2 | Claude Code OAuth + DeepSeek proxy; cache preserved | T13 |
| F8 | 3.5 | Real bug → draft PR | T2 (full) |
| F9 | 2 | 3 depts × 500/h; standby tiering | (capacity test) |
| F10 | 3 | Kill Knowledge → everything still works | T1 |
| F11 | 2 | Every §21 row has chaos test | (full matrix) |
| **Total L1** | **~30 weeks** | (drop F3b, F5b, simplify F4) | |
| **Total L2** | **~36 weeks** | Full as above | |

---

## §F Appendix F — Document Maintenance

- **Owner**: AEGIS tech lead (per arch §26 Q10)
- **Update cadence**: at end of each phase; bump spec version minor
- **Review trigger**: any change to arch doc §X MUST update corresponding
  sections in this spec (see Appendix C index)
- **Breaking changes to this spec**: bump major version; require Linear
  ticket + arch-doc amendment

---

*End of spec. Companion: `AEGIS_PLATFORM_ARCHITECTURE.md` v1.1.0.*