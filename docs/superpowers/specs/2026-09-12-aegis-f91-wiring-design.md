# AEGIS Phase F9.1 — Fair-Share + Standby Production Wiring

**Date:** 2026-09-12
**Phase:** F9.1 (wire F9 primitives onto the live dispatch path)
**Status:** Draft for review (brainstorming session 2026-09-12)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §7.3, §7.4
**Main spec:** [`2026-09-06-aegis-implementation-spec.md`](2026-09-06-aegis-implementation-spec.md) §F9
**Parent slice:** [`2026-09-09-aegis-f9-fairshare-standby-design.md`](2026-09-09-aegis-f9-fairshare-standby-design.md) (FSM + tests; tag `v0.1.0-f9-fairshare-standby`)

---

## Purpose

F9 shipped `FairShare` and `StandbyController` as libraries with unit and
integration tests. Neither is constructed in `gatewayd`. Dispatch still
FIFO-per-lane + least-loaded `PickNode`. The daemon accepts every
`*.dispatch`. This slice **wires** those primitives onto the production
path (N2: fail-open where a missing dept or a single-node cluster must
not block runs).

Does **not**: 8-hour capacity campaign (parent D5, still F9.1+), Prometheus
`aegis_fairshare_wait_seconds` collector, rewrite of
`StandbyController.Tick`, `FairShare.Pick` on the worker, 15-minute Asynq
priority bump, hot-reload of the dept roster.

---

## Locked Decisions

### D1. Slice = all four production holes

1. `Principal.DeptID` from OIDC group `dpt_*`
2. Asynq queue `{lane}:{dept}` + server weights as WRR
3. `gatewayd` Tick loop + `Registry.Active` + NATS per node
4. Daemon `active` flag; drop dispatch when false

Approach: **in-process Gateway controller**. Dispatcher filters `Active`;
daemon is a second gate. Not daemon-ranked roster (split-brain) and not
NATS-only (task already dequeued).

### D2. DeptID from OIDC `dpt_*` groups (not workspace map, not body)

```go
func DeptFromGroups(groups []string) string {
    // first groups[i] matching ^dpt_[a-z0-9_]+$
    // else "dpt_default"
}
```

Multiple matching groups: **first in claim order**, do not sort.
`Validate()` does not require `DeptID`.

| Source | Behavior |
|---|---|
| Mock | `Issue` already signs the whole `Principal`. `Verify`: if `DeptID == ""` then `DeptFromGroups(Groups)` |
| Keycloak | Parse `groups` string array; `DeptID = DeptFromGroups`. Missing claim → `dpt_default`, not 401 |
| Capability JWT | No new claim. `DeptFromGroups(Roles)` if `Groups` empty, else `dpt_default` |
| `POST /runs` | `DispatchTask.DeptID` from `PrincipalFrom` only. **Ignore** body `dept_id` |

### D3. Per-dept Asynq queues; worker does not call `FairShare.Pick`

Queue name:

```go
func LaneDeptQueue(lane, dept string) string
// lane ∈ {fast,ops,slow} (unknown → fast)
// dept must match ^dpt_[a-z0-9_]+$ else dpt_default
// return lane + ":" + dept
```

`Enqueue` uses `asynq.Queue(LaneDeptQueue(t.Lane, t.DeptID))` instead of
`LaneToPriorityQueueName`. Payload still carries the real `DeptID`.

Roster at process start: `AEGIS_FAIRSHARE_DEPTS` CSV plus always
`dpt_default`. Unknown dept at enqueue → queue `*:dpt_default`. No
hot-reload (Asynq `Config.Queues` is fixed at `Start`).

Server weight:

```
weight(lane, dept) = laneShare[lane] * max(DeptWeight[dept], 1)
laneShare: fast=5, ops=3, slow=1
```

One `DispatchHandler` on type `dispatch:run` for every registered queue.

`FairShare` stays for tests and as the `DeptWeight` table. The worker
**does not** call `Pick()`. 15-minute P1 bump on Asynq is **out of
slice** (Inspector rewrite). WRR across dept queues is the production
anti-monopoly.

### D4. Lexicographic NodeID roster; Signal is a target, not an increment

Sort online `NodeID` strings. Index 0 is never put to standby.

`StandbyController.Tick` on `StateActive` with depth ≥ 4 emits `wake`
every tick. The apply loop therefore treats `CountDelta` as **desired
extras**, not `+=`:

| Signal | Active nodes |
|---|---|
| `wake` +1 | index 0, 1 |
| `wake` +2 | index 0, 1, 2 |
| `sleep` | index 0 only |
| 1 online node | always Active |

Do not rewrite `Tick`. `ApplyStandby(reg, signal)` is new.

### D5. `Active` must survive tunnel heartbeats

`router/tunnel.go` `Upsert`s a full `NodeStatus` on identity/heartbeat.
A new `Active bool` would zero to `false` every 10s.

- `TouchHeartbeat(nodeID)` updates `Online` + `LastHeartbeat` only
- `SetActive(nodeID, bool)` is the only writer of `Active`
- First identity: `Active=true` if the node is new
- `PickNode`: `Online && Active`, then least `ActiveLoad`

### D6. Tick + NATS in `gatewayd`

- Interval 30s; skip the loop if Redis is unset
- Depth = Inspector pending (+ retry) count on queues matching `slow:`
- One controller, `workspace = "cluster"`
- NATS subject **overrides parent D3**:
  `aegis.v1.cluster.node.<node_id>.standby`
  body `{"active": true|false}`
- Parent subject `aegis.v1.<workspace>.control.standby` is **not**
  used this slice (count_delta cannot address a daemon)

### D7. Daemon second gate

Default `active = true` (work before the first Tick). Subscribe to
`aegis.v1.cluster.node.<own node-id>.standby`. When `active === false`,
log and **return without spawn**. Do not ack-fail the NATS message in a
way that storms; Gateway should not have published to an inactive node.

### D8. Isolation

Branch `feat/f9.1-wiring` (worktree at execution). Touch:

- `internal/auth/identity.go` (`DeptID`, `DeptFromGroups`)
- `internal/auth/keycloak.go` (`groups` claim)
- `internal/auth/mock.go` (Verify backfill)
- `internal/queue/scheduler.go` (`DeptID`, `LaneDeptQueue`)
- `internal/queue/worker.go` only if PickNode signature needs nothing —
  pick change lives in `internal/cluster/dispatcher.go`
- `internal/cluster/node_registry.go` (`Active`, `TouchHeartbeat`, `SetActive`)
- `internal/cluster/standby_apply.go` (`ApplyStandby`)
- `internal/cluster/dispatcher.go` (`Online && Active`)
- `internal/router/http_router.go` (stamp `DeptID`)
- `internal/router/tunnel.go` (heartbeat must not clobber `Active`)
- `cmd/gatewayd/main.go` (queue map, Tick loop, NATS publish)
- `node-daemon/daemon.mjs` + a small unit fixture
- tests next to those files

Do not restage F9 FSM, F4/F5/F6 WIP, or `docs/architecture/` untracked
HTML.

---

## Types (deltas)

```go
// auth.Principal adds:
DeptID string // dpt_* or dpt_default; empty until Verify/backfill

// queue.DispatchTask adds:
DeptID string `json:"dept_id,omitempty"`

// cluster.NodeStatus adds:
Active bool `json:"active"`
```

---

## Files

| Path | Role |
|---|---|
| `internal/auth/identity.go` | `DeptID`, `DeptFromGroups` |
| `internal/auth/keycloak.go` | `groups` claim |
| `internal/queue/scheduler.go` | `LaneDeptQueue`, Enqueue queue name |
| `internal/cluster/node_registry.go` | `Active`, Touch, SetActive |
| `internal/cluster/standby_apply.go` | Map Signal → SetActive |
| `internal/cluster/dispatcher.go` | Filter Active |
| `internal/router/http_router.go` | Stamp DeptID from principal |
| `internal/router/tunnel.go` | Heartbeat preserves Active |
| `cmd/gatewayd/main.go` | Queues cartesian product; Tick 30s; NATS |
| `node-daemon/daemon.mjs` | `active` flag + subscribe |

---

## Error / fail-open table

| Case | Behavior |
|---|---|
| No `dpt_*` group | `dpt_default`, 202 + enqueue |
| Dept not in `AEGIS_FAIRSHARE_DEPTS` | queue `lane:dpt_default`, payload keeps real DeptID |
| Redis down | no Tick loop; all nodes stay Active (startup default) |
| NATS publish fail | log; Registry.Active still applied (Dispatcher is source of truth) |
| Single node | never standby |
| Zero online nodes | PickNode error, Asynq retry (unchanged) |
| Daemon misses NATS | Dispatcher already skipped that node |

---

## Tests (always in fast CI except noted)

| File | Asserts |
|---|---|
| `internal/auth/dept_test.go` | match, default, first-of-many |
| `tests/unit/gateway/http_router_test.go` (extend) | bearer Groups → task.DeptID; body dept ignored |
| `internal/queue/scheduler_test.go` or unit | Enqueue queue `fast:dpt_eng`; bad dept → `fast:dpt_default` |
| `internal/cluster/dispatcher_test.go` | inactive skipped; least-loaded among Active |
| `internal/cluster/standby_apply_test.go` | lex order; sleep keeps index 0; wake+2 three nodes |
| `internal/cluster` heartbeat test | TouchHeartbeat does not flip Active |
| `node-daemon/test-fixtures/standby_active_test.mjs` | `active=false` does not spawn |

Do not require a live Asynq/NATS cluster for the unit table. Parent F9
FSM tests remain the hysteresis proof.

---

## Task sketch (expanded in the implementation plan)

1. `DeptFromGroups` + Principal/Keycloak/Mock + stamp on `POST /runs`
2. `LaneDeptQueue` + Enqueue + `gatewayd` queue map from env
3. `Active` / TouchHeartbeat / SetActive / PickNode filter
4. `ApplyStandby` + Tick loop + NATS publish
5. Daemon subscribe + drop dispatch
6. Regression: existing `/runs` 202 + T1 knowledge still pass

---

## Spec self-review

- No TBD. 8-hour campaign still explicitly deferred (parent D5).
- Parent D3 NATS subject is **overridden** (D6) with reason: per-node
  `active` bool. Documented, not silent.
- Heartbeat clobber is called out (D5) so implementers do not only add
  a field to `NodeStatus`.
- Wake-every-tick is handled by target apply (D4), not an FSM fork.
- `DeptID` empty on old tokens fail-opens to `dpt_default` so F9.1 does
  not 401 the fleet.
- Worker still least-loaded among Active nodes; FairShare WRR is the
  **queue** layer, not the node layer.
