# AEGIS Phase F11 — Observability + Chaos Design Supplement

**Date:** 2026-09-09
**Phase:** F11 (Observability + Chaos, 2 weeks L1+L2)
**Status:** Approved (brainstorming session 2026-09-09)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §21 (Failure matrix), §22 (Observability), §1.4 of spec
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F11

---

## Purpose

This document supplements the main spec §F11 with the F11-specific
decisions made during brainstorming. The main spec is the
architectural source of truth; this supplement records what was locked
in.

## Locked Decisions

### D1. Focused chaos coverage (6 of 16 §21 rows)

Per the L1/L2 trade-off: ship 6 high-value rows from arch §21
(red highlight = impact) as automated chaos tests; defer the remaining
10 to F11.1+:

1. **T2 / Node mất mạng** — kill gatewayd, in-flight node run
   completes (F4/F5 already produce the artifact outside the gateway).
2. **Node offline** — registry.SweepOffline transitions node to offline
   after missing heartbeats (F2's node_registry).
3. **Bus degraded** — two concurrent lease acquires on same key;
   second gets LeaseConflict (F8 leases).
4. **Budget exhausted** — TryCharge at 100% returns ErrBudgetExceeded
   (F6 TaskBudget; re-tested as chaos after wiring in F11).
5. **Cycle detected** — 3rd identical prompt returns ErrCycleDetected
   (F6 CycleDetector).
6. **Approval timeout** — MarkExpiredIfDue on Approval moves to
   `expired` (F4 capability layer).

### D2. Prometheus alerts YAML — 5 rules matching §22.2

```
- aegis_lane_slo_violated           (lane p95 > SLO for 15m)
- aegis_prompt_cache_regression     (hit_rate drop > 20%)
- aegis_orphan_rate_high            (> 5%)
- aegis_dept_budget_exceeded         (one dept > 90% monthly)
- aegis_audit_ledger_not_writing     (gap > 5m)
```

Each rule includes runbook URL (`/runbooks/<name>.md`).

### D3. Grafana dashboard JSON — lane/dept/node views

`deploy/grafana/aegis-slo.json` has 4 rows × 3 panels = 12 panels
covering all §22.1 metrics with panel-by-panel doc-link.

### D4. Runbooks — one markdown file per alert

5 runbooks at `docs/runbooks/`, each with template:
- Alert name
- What it means
- First 3 things to check
- How to mitigate
- How to page

### D5. Load test deferred to F11.1+

The 50k-person → 1500-concurrent → CI-scaled-down 150-concurrent for
5 min is too long for current CI. F11 ships the chaos matrix; F11.1+
adds the load harness.

## F11 Task Decomposition (final)

1. **Pre-flight** — verify F0–F9 still green.
2. `deploy/prometheus/alerts.yaml` (5 rules per §22.2).
3. `deploy/grafana/aegis-slo.json` (12 panels).
4. `docs/runbooks/{lane_slo,prompt_cache,orphan_rate,dept_budget,audit_ledger}.md` (5 files).
5. `tests/chaos/{gateway_kill,node_offline,lease_conflict,budget_exhausted,cycle_detected,approval_timeout}_test.mjs` (6 in-process chaos tests).
6. CI workflow addition (lint the alerts YAML + run chaos suite).
7. Final verification + tag `v0.1.0-f11-observability`.

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins.

## Cross-References

- Arch doc: §21 (failure matrix), §22.1 (required metrics), §22.2 (alerts)
- Main spec: §F11 acceptance criteria, §1.4 (alert contracts)
- F2 deliverables: `cmd/gatewayd/main.go` already serves `/metrics`
- F4 deliverables: existing `Approve`/`Deny` API used by approval-timeout test
- F5 deliverables: MarkExpiredIfDue on Approval (validated by chaos test)
- F6 deliverables: TaskBudget + CycleDetector (validated by chaos tests)
- F7 deliverables: proxy + hook interceptors (referenced in chaos tests where relevant)
- F8 deliverables: node-daemon regression (validated via in-process chaos)
- F9 deliverables: Standby FSM (already exercised by F9 unit tests)

---

*End of F11 supplement. Hand off to writing-plans skill.*
