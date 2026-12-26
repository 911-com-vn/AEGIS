# AEGIS Phase F4 — Capability Token + Approval Workflow Design Supplement

**Date:** 2026-09-08
**Phase:** F4 (Capability Token + Approval workflow, 2.5 weeks)
**Status:** Approved (brainstorming session 2026-09-08)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §4 (Capability Token), §5 (Approval), §9 (Tool Library)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F4
**Related:** §F0 (schema lock), §F2 (Gateway), §F3 (Security), §F7 (Interceptors)

---

## Purpose

This document supplements the main spec §F4 by capturing the **decisions
made during F4 brainstorming** that go beyond or refine the spec's
prescriptive guidance. The main spec is the architectural source of truth;
this supplement records what was locked in F4 scoping.

## Locked Decisions

### D1. Token format = JWT (RS256) with custom claims

Per spec §F4.1 confirmed. RS256-signed JWTs integrate naturally with
F3's existing `go-jose/v3` stack. Claims:

| Claim | Source | Purpose |
|---|---|---|
| `iss` | "aegis-gateway" | Token issuer identification |
| `sub` | `agt_xxx` | Principal ID (agent) or `usr_xxx` (human) |
| `aud` | "aegis-gateway" or workspace_id | Audience for downstream validation |
| `exp` | now + ttl | Standard expiry |
| `iat` | now | Issued-at (for clock-skew tolerance) |
| `scope` | []string | Action scopes (e.g., "git.push", "db.query") |
| `depth` | int | Current delegation depth (0 for top-level) |
| `max_depth` | int | Hard ceiling for this token (0 = no further delegation) |
| `parent_cap_id` | string (optional) | Token ID of the delegating parent |
| `authority_chain` | []string | N5: every principal that contributed to this chain |
| `risk_class` | string | "read" / "write.local" / "write.shared" / "destructive" (S7) |

Token format: `base64url(header).base64url(payload).base64url(signature)`.

### D2. Issuer embedded in Gateway (cmd/gateway)

Per spec §F4.1 confirmed. Same process as the existing F2 Gateway; no new
microservice. Rationale: F4 is 2.5 weeks of scope; spinning up a separate
binary adds deploy/monitor overhead without proportional value. Code is
segregated via `internal/capability/` package so the boundary is clean
for future extraction if needed.

### D3. Both CLI + web UI for approval

- **CLI**: `aegis approval {list, show, approve, reject}` (new `cmd/aegis-cli/` binary)
- **Web UI**: minimal Fiber-rendered HTML at `/admin/approvals` (no JS framework; uses `html/template`)

Both consume the same `ApprovalService` so business logic is shared.

### D4. Delegation depth = 3, configurable; rejection via cancellation channel

Per spec §F4.2:
- `max_depth=3` default; configurable per-org via `max_depth_override` field
- D0: parent agent `max_depth >= parent_depth + 1` (always satisfiable)
- D2: child `max_depth <= parent_max_depth - 1`
- D3: every capability action audited with full `authority_chain` (real N5)

On **rejection** (or any terminal non-approved state): emit a
`run.cancel` event to the F7 NATS subject `aegis.v1.<ws>.run.>`. F7
interceptors subscribe and cancel the running agent via the existing
interceptor cancellation channel. This integrates F4 with F7's
interceptor framework — no new mechanism needed.

## F4 Task Decomposition (final)

1. **Pre-flight** — Keycloak + PostgreSQL + F3 + F7 verified; new `cmd/aegis-cli/` dir + `db/migrations/` ready
2. **Capability token schema** — `capabilities` table migration (with append-only trigger per F3-style S6)
3. **Capability token interface** — `TokenIssuer` Go interface, `Claims` struct, `Scope` enum
4. **JWT issuer impl** — `JWTIssuer` with RS256 signing; depends on F3's `go-jose/v3` stack; periodic key rotation via F3's `internal/auth/rotation.go`
5. **Token minting endpoint** — `POST /api/v1/principals/:id/delegate` in `internal/router/principal_tokens.go`; depth-checked; audit-recorded
6. **Token verification middleware** — Fiber middleware that validates JWT, populates `Claims` in ctx; integrates with F3's `auth.RequireBearer` chain
7. **Approval state machine** — `Approval` struct, transitions (Pending → Approved/Denied/Expired), persistence
8. **Approval endpoints** — `POST /api/v1/approvals` (create) + `POST /api/v1/approvals/:id/decision` (decide)
9. **Approval CLI** — `cmd/aegis-cli/` with `approval list/show/approve/reject` subcommands
10. **Approval web UI** — Fiber routes serving HTML at `/admin/approvals` (anonymous `GET /healthz`-style, admin auth for actions)
11. **Rejection → cancellation channel** — emit `run.cancel` to F7 NATS subject; F7 interceptor subscribes and cancels
12. **Final verify + tag `v0.1.0-f4-capability`**

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F4-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §4 (Capability Token), §5 (Approval), §9 (Tool Library)
- Main spec: §F4 (full task descriptions), §1.5 (repo layout), §3.3 (auth chain), §9 (audit integration)
- F0 deliverables: Go module, internal/schemagen/, Makefile, T9 lint, CI workflow, ADRs
- F1 deliverables: Node Daemon
- F2 deliverables: Gateway Core (where F4 routes mount + where JWT signing keys are managed)
- F3 deliverables: `go-jose/v3` stack, periodic rotation helper, audit middleware/ledger (F4 reuses for D3 audit)
- F7 deliverables: NATS consumer + interceptor framework (F4 uses these for rejection cancellation)
- ADR-0001 (codegen deferral) — applicable; F4 uses raw SQL migrations
- ADR-0002 (L2 default) — F4 supports multi-tenant via `aud=workspace_id`

---

*End of F4 supplement. Hand off to writing-plans skill for implementation plan.*