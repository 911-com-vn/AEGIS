# AEGIS Phase F3 — Security Baseline Design Supplement

**Date:** 2026-09-07
**Phase:** F3 (Security Baseline, 2.5 weeks)
**Status:** Approved (brainstorming session 2026-09-07)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §20
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F3

---

## Purpose

This document supplements the main spec §F3 by capturing the **decisions
made during F3 brainstorming** that go beyond or refine the spec's
prescriptive guidance. The main spec is the architectural source of truth;
this supplement records what was locked in F3 scoping.

## Locked Decisions

### D1. OIDC provider for dev/staging = Keycloak self-host

Per spec §20.1 / §27.6 confirmed Keycloak. Run via docker-compose for dev
and staging. Production OIDC is out of scope for F3 (delegated to F9+
production hardening).

- Keycloak on port 8081
- Preconfigured aegis realm export at `deploy/keycloak/realm-export.json`
- IdentityProvider Go interface allows swapping in real Keycloak or mock

### D2. Audit ledger storage = PostgreSQL append-only

Per spec §20.4 confirmed. Schema: `audit_ledger` table with INSERT-only
grants + `BEFORE UPDATE OR DELETE` trigger that raises an exception.
Hash chain (SHA-256 of previous entry's serialized form) provides tamper
detection per spec §20.4.

- Production: PostgreSQL append-only
- F3 unit tests: in-memory interface (mock AuditLedger for unit tests)
- F3 e2e: real PostgreSQL via testcontainers-go

### D3. mTLS library = standard library `crypto/tls`

Per spec §20.1 / §24.1 confirmed. Go stdlib `crypto/tls` for cert
loading. Fiber v3 `ListenConfig.TLSConfig` for HTTPS/WSS.

- 0 new dependencies
- Production-grade TLS via stdlib
- Custom `internal/tls/certloader.go` for hot-reload from PEM files

### D4. RBAC + identity adapter pattern = interface with mock + real impl

Spec §27.6 / §F3.2 require identity adapter abstraction. F3 ships:

- `IdentityProvider` Go interface
- `MockIdentityProvider` (in-process, returns fake JWT for tests)
- `KeycloakIdentityProvider` (real OIDC, validates against Keycloak JWKS)

RBAC checks on routes use `principal_id` + `workspace_id` from the
validated token. Defer fine-grained RBAC (CASL-style policy engine) to
F4+ Capability Token.

### D5. JWT validation library = go-jose/v3

Spec §20.1 confirmed go-jose. We use `github.com/go-jose/go-jose/v3`
for full JOSE support (RS256, JWKS rotation, JWS + JWE).

- Production-grade crypto
- Built-in JWKS rotation handling
- Slightly larger than `golang-jwt/jwt/v5` but worth it for the
  rotation support

### D6. Secret rotation = periodic refresh (no watcher)

Per spec §24.2 / §F3.2 require automatic cert rotation. F3 ships:

- `internal/tls/certloader.go` polls disk every 5 minutes for new cert
  PEM files; if changed, atomically swap
- `internal/auth/jwks.go` fetches JWKS from Keycloak every 5 minutes
  (cache invalidation on rotation)
- No filesystem watcher (inotify-style) — simpler, sufficient for
  5-minute rotation SLA

## F3 Task Decomposition (final)

1. Pre-flight — Keycloak + PostgreSQL + Go verify
2. Identity adapter interface — `IdentityProvider` Go interface + types
3. Mock OIDC provider (in-process) — for unit tests
4. Real OIDC provider (Keycloak) — wire to docker-compose
5. JWT validation (go-jose/v3) — RS256 + JWKS fetch + claims
6. Bearer auth middleware — replace F2 placeholder
7. RBAC checks on routes (workspace_id + principal_id scope)
8. mTLS cert loader — PEM loader with periodic refresh
9. WSS mTLS — Fiber ListenConfig with TLSConfig
10. Audit ledger schema — PostgreSQL `audit_ledger` + triggers
11. Audit ledger Go interface + hash chain
12. Audit middleware — record every authenticated action
13. Secret rotation — periodic refresh (5 min)
14. CORS lockdown — Fiber middleware enforces allowlist (S2)
15. Final verify + tag `v0.1.0-f3-security`

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F3-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §20 (security), §20.1 (OIDC), §20.2 (12 rules S1-S12), §20.4 (audit ledger), §24.1 (tech stack)
- Main spec: §F3 (full task descriptions), §1.5 (repo layout), §27.6 (identity adapter)
- F0 deliverables: Go module, internal/schemagen/, Makefile, T9 lint, CI workflow, ADRs
- F1 deliverables: Node Daemon with WSS tunnel (will be hardened to mTLS in F3)
- F2 deliverables: Gateway Core (will have Bearer placeholder replaced with real OIDC + RBAC)
- ADR-0001 (codegen deferral) applies — schemas already locked in F0
- ADR-0002 (L2 default) applies — multi-tenant isolation required for RBAC

---

*End of F3 supplement. Hand off to writing-plans skill for implementation plan.*