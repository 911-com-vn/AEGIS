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
| `POST /runs` | `DispatchTask.DeptID` from `PrincipalFrom` only |

**State today, verified — because two rows read like small edits and are not:**

| Source | What exists now |
|---|---|
| Mock | `Issue` already signs the whole `Principal` (`internal/auth/mock.go`), so the backfill is a real but small change |
| Keycloak | **Zero `groups` handling** in `internal/auth/keycloak.go` (grep for `groups`/`Groups` returns nothing). Parsing the claim is entirely new code, not an extension of something present |
| Capability JWT | `capability.Capability` already carries `Roles []string` (`internal/capability/types.go:55`), so the fallback has a real field to read |
| `POST /runs` | The dispatch body has **no `dept_id` field at all** (`internal/router/http_router.go`). There is nothing to ignore — the rule is "do not add one", not "override an incoming one" |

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

`laneShare` matches the weights `gatewayd` already passes today
(`cmd/gatewayd/main.go` `Queues: {"fast":5,"ops":3,"slow":1}`), so the lane tier
is unchanged; only the dept axis is new.

**Source of `DeptWeight` (previously implied).** `FairShareConfig.DeptWeight`
exists (`internal/queue/fair_share.go:14`) but is populated ONLY by tests — no
env var, no loader, zero production callers. D3 names it in the weight formula,
so its source is fixed here rather than left to the implementer:

| Input | Source | Default |
|---|---|---|
| Dept roster | `AEGIS_FAIRSHARE_DEPTS` CSV | always plus `dpt_default` |
| Dept weight | `AEGIS_FAIRSHARE_WEIGHTS` CSV `dpt_eng=3,dpt_ops=1` | absent or unparsable ⇒ 1 for every dept |
| Lane share | hard-coded, as today | `fast=5, ops=3, slow=1` |

A dept present in the roster but absent from the weights map gets weight 1, which
is exactly what `max(DeptWeight[dept], 1)` already expresses.

One `DispatchHandler` on type `dispatch:run` for every registered queue.

`FairShare` stays as the `DeptWeight` holder and for its tests. The worker
**does not** call `Pick()`. 15-minute P1 bump on Asynq is **out of
slice** (Inspector rewrite). WRR across dept queues is the production
anti-monopoly.

### D3a. What this does NOT prove

Recorded explicitly so it is a decision on file, not a gap someone rediscovers
after shipping.

The F9 acceptance criterion is the **15-minute p99 wait bound** (parent spec D4),
and the parent proves it in `fair_share_test.go` **through `Pick()`**. This slice
wires the *queue* layer and deliberately does not call `Pick()`, so:

1. **The shipped mechanism is not the tested mechanism.** WRR across Asynq dept
   queues is a different scheduler from weighted-RR inside `FairShare.pick()`.
   It is a reasonable substitute, but nothing has measured it against the bound.
2. **`FairShare.Pick` is dead code in production.** Verified: no non-test caller
   anywhere in `cmd/` or `internal/`. After F9.1 it still has none.
3. **The bound therefore stays unverified end-to-end after F9.1**, and the parent
   D5 capacity campaign is deferred again (parent deferred it *to* F9.1; this
   slice defers it past F9.1).

Consequence for the implementation plan: the task sketch must not claim the p99
bound as satisfied. If the bound matters, the 15-minute Asynq priority bump (the
item this slice defers) is what would produce it at the queue layer, and it needs
a follow-up slice with the long-running harness.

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

**Prerequisite — the depth probe does not exist yet.** The depth rule below needs
an Asynq Inspector. There is none anywhere in the repo:

```go
// internal/queue/scheduler.go:57 — CURRENT, and wrong
// Scheduler wraps Asynq Client + Inspector.
type Scheduler struct {
	client *asynq.Client      // <- the only field
}
```

The comment claims an Inspector the struct does not have, so an implementer who
trusts it will look for `Scheduler.Inspector` and not find it. The plan must
construct one explicitly — `asynq.NewInspector(asynq.RedisClientOpt{Addr:
cfg.RedisAddr})` — and the stale comment is corrected as part of this slice
(D8 file list).

- Interval 30s; skip the loop if Redis is unset
- Depth = Inspector pending (+ retry) count on queues matching `slow:`
  (`Inspector.Queues()` then `Inspector.GetQueueInfo(name)`; the inspector also
  needs `Close()`, which the current `Scheduler` has no lifecycle for)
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

Branch `feat/f9.1-wiring` (worktree at execution).

**Modify (existing files, all verified present):**

- `internal/auth/identity.go` (`DeptID`, `DeptFromGroups`)
- `internal/auth/keycloak.go` (`groups` claim — new code, see D2)
- `internal/auth/mock.go` (Verify backfill)
- `internal/queue/scheduler.go` (`DeptID` plumbing, `LaneDeptQueue`, enqueue queue
  name, and correcting the stale "Client + Inspector" comment — see D6)
- `internal/queue/worker.go` only if the dispatch signature needs it — the pick
  change itself lives in `internal/cluster/dispatcher.go`
- `internal/cluster/node_registry.go` (`Active`, `TouchHeartbeat`, `SetActive`)
- `internal/cluster/dispatcher.go` (`Online && Active`)
- `internal/router/http_router.go` (stamp `DeptID`)
- `internal/router/tunnel.go` (heartbeat must not clobber `Active`)
- `cmd/gatewayd/main.go` (queue map, Asynq Inspector, Tick loop, NATS publish)
- `node-daemon/daemon.mjs`

**Create (new files):**

- `internal/cluster/standby_apply.go` (`ApplyStandby`) — named in the Files table
  as a role; it does not exist today, so it is a new file, not an edit
- `node-daemon/test-fixtures/standby_active_test.mjs`
- tests next to the modified files (see the Tests table — none of the five named
  test files exist yet)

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

- **No TBD in the design itself.** Two inputs were previously implicit and are now
  fixed: the source of `DeptWeight` (D3) and the fact that the depth probe must be
  built rather than found (D6, prerequisite).
- **Two claims were wrong and were found by checking the code**, which is why D2
  and D6 now carry a "state today" note: `internal/queue/scheduler.go` has no
  Inspector despite its comment claiming one, and `POST /runs` has no `dept_id`
  field to ignore. Two further items were mis-framed rather than wrong: the
  Keycloak `groups` row describes entirely new code, and `standby_apply.go` was
  listed as a file to "touch" when it does not exist yet.
- The F9 acceptance criterion is **not met by this slice** — see D3a. Recorded so
  the implementation plan cannot claim it.
- 8-hour campaign still explicitly deferred (parent D5, which had deferred it *to*
  F9.1; this slice defers it past F9.1).
- Parent D3 NATS subject is **overridden** (D6) with reason: per-node
  `active` bool. Documented, not silent.
- Heartbeat clobber is called out (D5) so implementers do not only add
  a field to `NodeStatus`.
- Wake-every-tick is handled by target apply (D4), not an FSM fork.
- `DeptID` empty on old tokens fail-opens to `dpt_default` so F9.1 does
  not 401 the fleet.
- Worker still least-loaded among Active nodes; FairShare WRR is the
  **queue** layer, not the node layer.
