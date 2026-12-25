# AEGIS Phase F5 — Approval HITL Workflow Design Supplement

**Date:** 2026-09-07
**Phase:** F5 (Approval HITL workflow, 2 weeks)
**Status:** Approved (brainstorming session 2026-09-07)
**Delta:** `F5-Δ1` (2026-12-26, đã cài đặt) thay mục webhook receiver: [thiết kế](2026-12-26-aegis-approval-webhook-design.md)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §5 (Approval), §9.4 (Approval flow)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F5
**Related:** §F3 (audit), §F4 (capability), §F2 (Gateway routes), §F7 (NATS cancel)

---

## Purpose

This document supplements the main spec §F5 by capturing the **decisions
made during F5 brainstorming**. The main spec is the architectural source of
truth; this supplement records what was locked in F5 scoping.

## Locked Decisions

### D1. Notification channels = Email + Webhook (HMAC-signed only)

Per spec §F5.2, F5 ships with exactly two notification channels:

- **Email** (via SMTP relay configured by `AEGIS_SMTP_URL` env var)
- **Webhook** (HTTP POST to per-workspace URL with HMAC-SHA256 signature)

Slack / PagerDuty / SMS are deferred to F5.1+ (production hardening).

### D2. Webhook signature = HMAC-SHA256 v1 only

Per spec §F5.2 S5:

- Header: `X-AEGIS-Signature: v1=<hex>`
- Compute: `HMAC-SHA256(secret, body_bytes)`
- Constant-time comparison on receiver side
- Per-workspace signing key (config file)

Multi-version (v1, v2) and key rotation deferred to F9+ production hardening.

### D3. No delegation (simpler)

Per spec §F5.1, F5 ships without human-to-human delegation:

- Only the assigned approver (per F5 routing config) can decide
- Vacationing approver blocks all work — operational concern, not architectural
- Forward / multi-level delegation deferred to F6+ (Capability Token + Agent Control surface) or F5.1

This dramatically simplifies the F5 data model: `Approval.ApproverID` is the single decision point, no `DelegatedFrom` or chain tracking needed.

### D4. Escalation chain (1h → 4h → 24h → auto-deny)

Per spec §F5.2 and the deferred F4 escalation work:

- **T+1h**: no decision → send reminder email to original approver
- **T+4h**: no decision → escalate to on-call (per-workspace config); record escalation in audit
- **T+24h**: no decision → auto-deny with `Outcome: "expired"` and audit entry; emit F7 NATS `run.cancel` for the underlying run (mirrors F4 Task 10's reject flow)

A background ticker (started in `cmd/gatewayd/main.go`) drives the escalation. Each pending approval is checked every minute; expired stages fire their action. Idempotent — safe to run multiple times.

### D5. Static routing (per-workspace)

Per spec §F5.1:

- Configuration: `aegis_routing.yaml` file, loaded at startup
- Schema:
  ```yaml
  routes:
    - workspace_id: ws_super_app
      approvers: [usr_alice, usr_bob]
      on_call: usr_ono
    - workspace_id: ws_default
      approvers: [usr_default]
      on_call: usr_ono
  ```
- Falls back to `on_call` (single shared value, e.g., `usr_ono`) when no approvers match

No dynamic rules (no risk_class-based routing in F5). Defer to F5.1+.

### D6. Idempotency keys = `Idempotency-Key` header (UUID, 24h Redis)

Per spec §F5.2:

- Receivers MUST send `Idempotency-Key: <uuid>` header on every webhook POST
- Gateway caches `(key, response_body)` for 24h in Redis (LRU eviction)
- Replay of same key returns cached response (200 OK with cached body), no side effects
- F5 ships with Redis backend; in dev mode, falls back to in-memory map (with periodic flush warning)

## F5 Task Decomposition (final)

1. **Pre-flight** — verify F0–F4 still green + Redis + NATS + Postgres running
2. **Routing config** — `internal/approval/routing.go` (Router interface + YAML loader + lookup)
3. **Idempotency store** — `internal/approval/idempotency.go` (Redis-backed cache + in-memory dev fallback)
4. **Notification dispatcher** — `internal/approval/notifier.go` (Email + Webhook impls behind Notifier interface)
5. **Escalation engine** — `internal/approval/escalation.go` (Timer + 3-stage state machine)
6. **Escalation worker** — `internal/approval/worker.go` (background ticker in cmd/gatewayd/main.go)
7. **Webhook receiver** — `internal/approval/webhook_receiver.go` (POST /api/v1/webhooks/approvals + HMAC verify + Idempotency-Key)
8. **Routing integration** — wire Router + Notifier + Idempotency into existing POST /api/v1/approvals (F4)
9. **CLI extension** — extend cmd/aegis-cli/approval.go with `pending` subcommand
10. **Final verify + tag `v0.1.0-f5-approval`**

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F5-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §5 (Approval flow), §9.4 (Approval flow)
- Main spec: §F5 (full task descriptions), §1.5 (repo layout), §5.4 (escalation rules)
- F0 deliverables: Go module, internal/schemagen/, Makefile, T9 lint, CI workflow, ADRs
- F1 deliverables: Node Daemon
- F2 deliverables: Gateway Core
- F3 deliverables: `audit.Ledger` + `audit.Event`, mTLS, periodic rotation, identity provider
- F4 deliverables: `capability.Approval` (state machine), `internal/router/approval.go` (HTTP endpoints), `internal/router/approve.go` (F7 NATS cancel)
- F7 deliverables: NATS consumer with `run.cancel` subject subscription (consumed by F5 escalation)

---

*End of F5 supplement. Hand off to writing-plans skill for implementation plan.*