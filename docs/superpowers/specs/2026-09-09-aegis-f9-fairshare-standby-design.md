# AEGIS Phase F9 — Fair-Share + Standby Tiering Design Supplement

**Date:** 2026-09-09
**Phase:** F9 (Fair-share + Standby tiering + Capacity test, 2 weeks L1+L2)
**Status:** Approved (brainstorming session 2026-09-09)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §16 (Fair-Share), §17 (Standby)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F9

---

## Purpose

This document supplements the main spec §F9 by capturing the F9-specific
decisions made during brainstorming. The main spec is the architectural
source of truth; this supplement records what was locked in for F9.

## Locked Decisions

### D1. FairShare is already implemented

`internal/queue/fair_share.go` was committed at `add80e6 feat(queue)`
with 3-level RR (dept → workspace → principal) and anti-starvation
bump. Existing unit tests at
`tests/unit/gateway/fair_share_test.go` cover the basic RR distribution.

F9 adds:
- An integration-level synthetic-load test
  (`tests/integration/fair_share_test.go`) that drives 3 depts at
  500 tasks/hour × ~30s burst and asserts `wait_time.p99 < 15m`
  equivalent (under burst that maps to <500ms in tests).

### D2. Standby controller = in-process FSM with injectable clock

`internal/cluster/standby_controller.go` implements a 3-state FSM:

```
ACTIVE → DRAINING → STANDBY → ACTIVE
```

Per spec §F9.4 thresholds:
- **Wake**: queue depth 4–8 → request +1 active node; 8+ → +2.
- **Sleep**: queue depth 0 sustained for 10 minutes → DRAINING; after
  2 minute cooldown → STANDBY.
- **Hysteresis**: 2 minute cooldown prevents flapping (arch §17.3).

Tick interval default 30s; tunable for tests. The clock is injectable
via a `Clock` interface (production = real `time.Now`, tests = `FakeClock`)
so deterministic transitions can be asserted.

### D3. NATS wake/sleep signaling

Wakes and sleeps publish on NATS subject
`aegis.v1.<workspace>.control.standby` (per spec §F9.4).
The controller emits `{event: "wake" | "sleep", workspace, count_delta}`;
subscribers (the cluster controller, the Admin Console "Nodes" page)
react.

### D4. Anti-starvation at the integration level

The 15-minute p99 bound (spec §F9.2) is a numeric cap that the queue
honors: tasks waiting longer than the cap get priority-bumped on next
Pick(). Tested in `fair_share_test.go` by simulating one dept flooding
and verifying other depts' tasks still flow within the bound.

### D5. Capacity test deferred to F9.1+ (optional)

The spec's "3 depts × 500 tasks/hour × 8 hours sustained" capacity
test is deferred to F9.1+ — F9 ships the implementation; F9.1+ adds the
long-running load harness (12 hours is too long for CI).

## F9 Task Decomposition (final)

1. **Pre-flight** — verify F0–F8 still green.
2. `internal/cluster/standby_controller.go` + unit tests (FSM).
3. `tests/integration/fair_share_test.go` (3-dept synthetic load).
4. `tests/integration/standby_tiering_test.go` (wake + sleep + 2-min cooldown).
5. Final verification + tag `v0.1.0-f9-fairshare-standby`.

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F9-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §16 (Fair-Share), §17 (Standby)
- Main spec: §F9 (acceptance criteria, deliverables)
- F2 deliverables: `internal/queue/fair_share.go` (3-level RR, already merged as `add80e6`)
- F4 deliverables: bearer auth (per-principal queue weighting reads via Claims)

---

*End of F9 supplement. Hand off to writing-plans skill for implementation plan.*
