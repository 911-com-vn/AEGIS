# AEGIS F9.1 — Fair-Share + Standby Production Wiring Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Wire F9 `FairShare` weights and `StandbyController` onto live dispatch: dept-stamped Asynq queues, `Registry.Active`, NATS per-node standby, daemon drop when inactive.

**Architecture:** Gateway is source of truth. `Enqueue` uses `{lane}:{dept}` queues with laneShare×DeptWeight. A 30s Tick reads Asynq **Inspector** (must be constructed — `Scheduler` has no Inspector today) depth on `slow:*`, calls existing `Tick` without modifying it, then `ApplyStandby` sets a **target** Active roster (lex NodeID, index 0 never sleeps). Dispatcher picks `Online && Active`. Daemon is a second gate.

**Tech Stack:** Go 1.27.1, Asynq Inspector, NATS core subscribe, Node 22 `node --test`. No new Go module deps.

**Spec:** [`docs/superpowers/specs/2026-09-12-aegis-f91-wiring-design.md`](../specs/2026-09-12-aegis-f91-wiring-design.md) (read D3a: **do not claim the 15-minute p99 bound**). Parent FSM: [`2026-09-09-aegis-f9-fairshare-standby-design.md`](../specs/2026-09-09-aegis-f9-fairshare-standby-design.md).

## Global Constraints

- Branch `feat/f9.1-wiring` (worktree at execution). Do not restage F9 FSM files, F4/F5/F6 WIP, or untracked `docs/architecture/` HTML.
- T9: no org tokens (`super_app`, `911sd`, …) in new files.
- Do **not** rewrite `StandbyController.Tick` or call `FairShare.Pick` from the worker.
- Do **not** add `dept_id` to the `POST /runs` JSON body (spec D2: the field does not exist; do not add one).
- Do **not** claim `wait_time.p99 < 15m` in commit messages or tests (spec D3a).
- Fail-open: missing `dpt_*` → `dpt_default`; unknown dept queue → `lane:dpt_default`; Redis unset → no Tick, nodes stay Active.
- One conventional commit per task.
- TDD: red → green → commit.

## File map

| Path | Task | Role |
|---|---|---|
| `internal/auth/identity.go` | 1 | `DeptID`, `DeptFromGroups`, `FillDeptID` |
| `internal/auth/dept_test.go` | 1 | Create |
| `internal/auth/keycloak.go` | 1 | `groups` claim (new; file has none today) |
| `internal/auth/mock.go` | 1 | Verify backfill |
| `internal/router/http_router.go` | 1 | Stamp `DispatchTask.DeptID` from principal |
| `tests/unit/gateway/http_router_test.go` | 1, 6 | Bearer Groups → DeptID |
| `internal/queue/scheduler.go` | 2 | `DeptID` on task, `LaneDeptQueue`, Enqueue, fix Inspector comment |
| `internal/queue/fairshare_env.go` | 2 | Roster + weights from env; `BuildAsynqQueues` |
| `internal/queue/fairshare_env_test.go` | 2 | Create |
| `internal/queue/lane_dept_test.go` | 2 | Create (no Redis) |
| `cmd/gatewayd/main.go` | 2, 4 | Queue map; Inspector; Tick; NATS |
| `internal/cluster/node_registry.go` | 3 | `Active`, `TouchHeartbeat`, `SetActive` |
| `internal/cluster/dispatcher.go` | 3 | `Online && Active` |
| `internal/router/tunnel.go` | 3 | Register + heartbeat without clobber |
| `tests/unit/gateway/dispatcher_test.go` | 3 | Inactive skip; set `Active: true` on old fixtures |
| `internal/cluster/standby_apply.go` | 4 | **Create** `ApplyStandby` + `SlowQueueDepth` |
| `internal/cluster/standby_apply_test.go` | 4 | Create |
| `node-daemon/standby_gate.mjs` | 5 | **Create** parse + accept helper |
| `node-daemon/daemon.mjs` | 5 | Flag + subscribe + drop |
| `node-daemon/test-fixtures/standby_active_test.mjs` | 5 | Create |

`FairShare.Pick` remains test-only. Do not add production callers.

---

## Task 0: Preflight

**Files:** none

- [ ] **Step 1: Go version**

```bash
go version
```

Expected: `go1.27`.

- [ ] **Step 2: Worktree `feat/f9.1-wiring`** via using-git-worktrees. Do not commit unrelated `??` paths.

- [ ] **Step 3: Baseline**

```bash
go test -race -count=1 ./internal/auth/ ./internal/queue/ ./internal/cluster/ ./tests/unit/gateway/ ./tests/chaos/
node --test node-daemon/test-fixtures/nats_client_test.mjs
```

Expected: Go packages pass (skip Redis tests if no Redis). NATS fixture may skip without a server — that is existing behavior.

- [ ] **Step 4: No commit.**

---

## Task 1: `DeptFromGroups` + stamp on `POST /runs`

**Files:**
- Modify: `internal/auth/identity.go` (add field + funcs after `Principal`)
- Modify: `internal/auth/mock.go` (`Verify` return path)
- Modify: `internal/auth/keycloak.go` (`keycloakClaims` + `Principal` fill)
- Modify: `internal/router/http_router.go` (~line 189 `DispatchTask{...}`)
- Modify: `tests/unit/gateway/http_router_test.go` (`testToken` + new test)
- Create: `internal/auth/dept_test.go`

**Interfaces:**
- Consumes: existing `Principal`, `MockProvider.Verify`, `PrincipalFrom`
- Produces:
  - `func DeptFromGroups(groups []string) string`
  - `func FillDeptID(p *Principal)` — if `p.DeptID == ""` set `DeptFromGroups(p.Groups)`
  - `Principal.DeptID string`
  - `DispatchTask.DeptID` is added in Task 2; this task may set a string on the struct **only after Task 2** OR add `DeptID` on `DispatchTask` here so the router compiles. **Add `DeptID` on `DispatchTask` in this task** (one-line field); Enqueue still ignores it until Task 2.

- [ ] **Step 1: Failing tests**

File: `internal/auth/dept_test.go`

```go
package auth

import (
	"context"
	"testing"
)

func TestDeptFromGroups(t *testing.T) {
	if got := DeptFromGroups(nil); got != "dpt_default" {
		t.Fatalf("nil: %q", got)
	}
	if got := DeptFromGroups([]string{"eng", "dpt_sales", "dpt_ops"}); got != "dpt_sales" {
		t.Fatalf("first dpt_*: %q", got)
	}
	if got := DeptFromGroups([]string{"DPT_ENG"}); got != "dpt_default" {
		t.Fatalf("wrong case must not match: %q", got)
	}
}

func TestMockVerifyBackfillsDeptID(t *testing.T) {
	m := NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	tok, err := m.Issue(Principal{
		ID:     "usr_test",
		Kind:   KindHuman,
		Groups: []string{"dpt_eng"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if p.DeptID != "dpt_eng" {
		t.Fatalf("DeptID=%q", p.DeptID)
	}
}
```

Add to `http_router_test.go` (do **not** put `dept_id` in the JSON body):

```go
func TestDispatchStampsDeptIDFromBearerGroups(t *testing.T) {
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	app := fiber.New()
	router.RegisterRoutes(app, hub, rec, idem, idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)

	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_test",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
		Groups:     []string{"dpt_eng"},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       "hello",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if rec.tasks[0].DeptID != "dpt_eng" {
		t.Fatalf("DeptID=%q want dpt_eng", rec.tasks[0].DeptID)
	}
}
```

- [ ] **Step 2: Run — expect fail**

```bash
go test -race -count=1 ./internal/auth/ -run 'DeptFromGroups|MockVerifyBackfills'
go test -race -count=1 ./tests/unit/gateway/ -run TestDispatchStampsDeptIDFromBearerGroups
```

Expected: `DeptFromGroups` undefined; router test: `DeptID` missing on task.

- [ ] **Step 3: Minimal implementation**

`identity.go` — add field and:

```go
var reDept = regexp.MustCompile(`^dpt_[a-z0-9_]+$`)

func DeptFromGroups(groups []string) string {
	for _, g := range groups {
		if reDept.MatchString(g) {
			return g
		}
	}
	return "dpt_default"
}

func FillDeptID(p *Principal) {
	if p == nil || p.DeptID != "" {
		return
	}
	p.DeptID = DeptFromGroups(p.Groups)
}
```

Capability JWT has `Roles` but `POST /runs` uses bearer `PrincipalFrom` only. Export `DeptFromGroups` so a later Claims→Principal path can pass `Roles`. **Do not** add `Roles` onto `Principal` this task.

`mock.go` `Verify`: before `return pl.Principal, nil` call `FillDeptID(&pl.Principal)`.

`keycloak.go` — this is **new code**, not an extension of existing groups handling:

```go
type keycloakClaims struct {
	Email             string   `json:"email"`
	PreferredUsername string   `json:"preferred_username"`
	Groups            []string `json:"groups"`
}
```

After building `p`, `p.Groups = c.Groups; FillDeptID(&p)` then `Validate`.

`DispatchTask` in `scheduler.go` add:

```go
DeptID string `json:"dept_id,omitempty"`
```

`http_router.go` after constructing `task := queue.DispatchTask{...}`:

```go
		if p, ok := auth.PrincipalFrom(c); ok {
			task.DeptID = p.DeptID
			if task.DeptID == "" {
				task.DeptID = auth.DeptFromGroups(p.Groups)
			}
		}
```

Do not add `DeptID` to the request body struct.

- [ ] **Step 4: Pass**

```bash
go test -race -count=1 ./internal/auth/ ./tests/unit/gateway/ -count=1
```

- [ ] **Step 5: Commit**

```bash
git add internal/auth/identity.go internal/auth/dept_test.go internal/auth/mock.go \
  internal/auth/keycloak.go internal/queue/scheduler.go internal/router/http_router.go \
  tests/unit/gateway/http_router_test.go
git commit -m "feat(auth): stamp DispatchTask.DeptID from dpt_* groups"
```

---

## Task 2: `LaneDeptQueue` + env roster/weights + `gatewayd` queue map

**Files:**
- Modify: `internal/queue/scheduler.go` (`Enqueue` queue name; comment on `Scheduler`)
- Create: `internal/queue/lane_dept_test.go`
- Create: `internal/queue/fairshare_env.go`
- Create: `internal/queue/fairshare_env_test.go`
- Modify: `cmd/gatewayd/main.go` (`asynq.Config.Queues`)

**Interfaces:**
- Consumes: `DispatchTask.DeptID` (Task 1)
- Produces:
  - `func LaneDeptQueue(lane, dept string) string`
  - `func ParseDeptRoster(csv string) []string` — always includes `dpt_default`, unique, keep CSV order then append default if missing
  - `func ParseDeptWeights(csv string) map[string]int` — `dpt_eng=3,dpt_ops=1`; bad pairs skipped; missing ⇒ empty map (callers use weight 1)
  - `func BuildAsynqQueues(depts []string, weights map[string]int) map[string]int`
  - `LaneShare`: fast=5, ops=3, slow=1

- [ ] **Step 1: Failing tests**

`internal/queue/lane_dept_test.go`:

```go
package queue

import "testing"

func TestLaneDeptQueue(t *testing.T) {
	if got := LaneDeptQueue("fast", "dpt_eng"); got != "fast:dpt_eng" {
		t.Fatalf("%q", got)
	}
	if got := LaneDeptQueue("nope", "dpt_eng"); got != "fast:dpt_eng" {
		t.Fatalf("unknown lane: %q", got)
	}
	if got := LaneDeptQueue("slow", ""); got != "slow:dpt_default" {
		t.Fatalf("empty dept: %q", got)
	}
	if got := LaneDeptQueue("slow", "evil"); got != "slow:dpt_default" {
		t.Fatalf("bad dept: %q", got)
	}
}
```

`internal/queue/fairshare_env_test.go`:

```go
package queue

import "testing"

func TestParseDeptRosterAlwaysDefault(t *testing.T) {
	got := ParseDeptRoster("dpt_eng,dpt_ops")
	want := []string{"dpt_eng", "dpt_ops", "dpt_default"}
	if len(got) != 3 || got[0] != "dpt_eng" || got[2] != "dpt_default" {
		t.Fatalf("%v want %v", got, want)
	}
	if got := ParseDeptRoster(""); len(got) != 1 || got[0] != "dpt_default" {
		t.Fatalf("empty csv: %v", got)
	}
}

func TestParseDeptWeights(t *testing.T) {
	m := ParseDeptWeights("dpt_eng=3,dpt_ops=1,nope,dpt_x=0")
	if m["dpt_eng"] != 3 || m["dpt_ops"] != 1 {
		t.Fatalf("%v", m)
	}
	if _, ok := m["dpt_x"]; ok {
		t.Fatal("zero weight must be omitted so max(w,1) applies at build")
	}
}

func TestBuildAsynqQueues(t *testing.T) {
	q := BuildAsynqQueues([]string{"dpt_eng", "dpt_default"}, map[string]int{"dpt_eng": 3})
	if q["fast:dpt_eng"] != 15 { // 5*3
		t.Fatalf("fast:dpt_eng=%d", q["fast:dpt_eng"])
	}
	if q["slow:dpt_default"] != 1 { // 1*1
		t.Fatalf("slow:dpt_default=%d", q["slow:dpt_default"])
	}
	if _, ok := q["fast"]; ok {
		t.Fatal("bare lane names must not remain")
	}
}
```

- [ ] **Step 2: Fail**

```bash
go test -race -count=1 ./internal/queue/ -run 'LaneDeptQueue|ParseDept|BuildAsynq'
```

- [ ] **Step 3: Implement**

```go
func LaneDeptQueue(lane, dept string) string {
	switch lane {
	case "slow", "ops", "fast":
	default:
		lane = "fast"
	}
	if !reDeptID.MatchString(dept) { // ^dpt_[a-z0-9_]+$
		dept = "dpt_default"
	}
	return lane + ":" + dept
}
```

Duplicate the dept regex in `queue` (do not import `auth` from `queue`). Keep `LaneToPriorityQueueName` for now but **stop using it in Enqueue**.

`Enqueue`: `asynq.Queue(LaneDeptQueue(t.Lane, t.DeptID))`.

Fix `Scheduler` comment to: `Scheduler wraps an Asynq Client. The Inspector used for standby depth lives in gatewayd, not on this struct.`

`fairshare_env.go`: parse CSV; `BuildAsynqQueues` iterates depts × {fast,ops,slow}.

`gatewayd` replace the three-queue map:

```go
depts := queue.ParseDeptRoster(os.Getenv("AEGIS_FAIRSHARE_DEPTS"))
weights := queue.ParseDeptWeights(os.Getenv("AEGIS_FAIRSHARE_WEIGHTS"))
dispatchSrv = asynq.NewServer(..., asynq.Config{
    Concurrency: 10,
    Queues:      queue.BuildAsynqQueues(depts, weights),
})
```

- [ ] **Step 4: Pass** `go test -race -count=1 ./internal/queue/` (Redis tests still skip if down). Existing `TestSchedulerEnqueue` with empty DeptID must still enqueue (`ops:dpt_default`).

- [ ] **Step 5: Commit** `feat(queue): enqueue to lane:dept Asynq queues`

---

## Task 3: `Active` survives heartbeat; `PickNode` filters

**Files:**
- Modify: `internal/cluster/node_registry.go`
- Modify: `internal/cluster/dispatcher.go`
- Modify: `internal/router/tunnel.go` (identity + heartbeat cases)
- Modify: `tests/unit/gateway/dispatcher_test.go` (fixtures need `Active: true`; new skip-inactive test)
- Test: heartbeat preserve — `internal/cluster/registry_active_test.go` (create; package `cluster`)

**Interfaces:**
- Produces:
  - `NodeStatus.Active bool`
  - `func (r *Registry) TouchHeartbeat(nodeID string, now time.Time)`
  - `func (r *Registry) SetActive(nodeID string, active bool)`
  - `func (r *Registry) Register(nodeID string, now time.Time)` — new node `Online=true, Active=true`; existing: Online=true, keep Active
  - `PickNode`: only `s.Online && s.Active`

**Existing dispatcher tests** construct `NodeStatus{Online: true, ...}` without `Active`. After this task they **must** set `Active: true` or PickNode returns `ErrNoNodesAvailable`. Update those fixtures in the same task.

- [ ] **Step 1: Failing tests**

`internal/cluster/registry_active_test.go`:

```go
package cluster

import (
	"testing"
	"time"
)

func TestTouchHeartbeatPreservesActive(t *testing.T) {
	r := NewRegistry()
	r.Register("node_a", time.Now())
	r.SetActive("node_a", false)
	r.TouchHeartbeat("node_a", time.Now())
	s, ok := r.Get("node_a")
	if !ok || s.Active {
		t.Fatalf("Active clobbered: %+v ok=%v", s, ok)
	}
	if !s.Online {
		t.Fatal("should stay online")
	}
}
```

`dispatcher_test.go` add:

```go
func TestDispatcherSkipsInactive(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_sleep", Online: true, Active: false, ActiveLoad: 0, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_work", Online: true, Active: true, ActiveLoad: 5, LastHeartbeat: time.Now()})
	disp := cluster.NewDispatcher(reg)
	got, err := disp.PickNode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != "node_work" {
		t.Fatalf("got %q", got)
	}
}
```

And set `Active: true` on existing `TestDispatcherPicksLeastLoaded` / `SkipsOffline` / `NoNodes` fixtures that should be pickable.

- [ ] **Step 2: Fail** — `SetActive` / `TouchHeartbeat` undefined; skip-inactive may pick `node_sleep`.

- [ ] **Step 3: Implement**

`SetActive` no-op if node unknown. `TouchHeartbeat` no-op if unknown. `Register`: if missing, insert Active=true; if present, set Online=true and LastHeartbeat, **leave Active**.

`PickNode`:

```go
		if !s.Online || !s.Active {
			continue
		}
```

`tunnel.go` identity: `reg.Register(msg.NodeID, time.Now())`. Heartbeat: `reg.TouchHeartbeat(nodeID, time.Now())`. Disconnect: keep using Upsert **or** add `SetOffline` that sets Online=false without changing Active. Prefer:

```go
func (r *Registry) SetOffline(nodeID string, now time.Time) {
    // Online=false, LastHeartbeat=now, Active unchanged
}
```

so a node that reconnects via `Register` keeps prior Active if we document Register-on-existing keeps Active (yes). Disconnect SetOffline.

- [ ] **Step 4: Pass** `go test -race -count=1 ./internal/cluster/ ./tests/unit/gateway/ -run Dispatcher`

Also run mock_wss tests if they Upsert without Active — fix fixtures the same way (`Active: true`).

```bash
go test -race -count=1 ./tests/unit/gateway/
```

- [ ] **Step 5: Commit** `feat(cluster): persist node Active across heartbeats`

---

## Task 4: `ApplyStandby` + Inspector depth + Tick + NATS

**Files:**
- Create: `internal/cluster/standby_apply.go`
- Create: `internal/cluster/standby_apply_test.go`
- Modify: `cmd/gatewayd/main.go` (Inspector, 30s loop, publish)
- Modify: `internal/queue/scheduler.go` only if comment leftover

**Interfaces:**
- Consumes: `cluster.Signal` from existing `Tick`; `Registry.SetActive`; Task 3 Register
- Produces:
  - `func ApplyStandby(reg *Registry, sig Signal)`
  - `func StandbySubject(nodeID string) string` → `aegis.v1.cluster.node.<nodeID>.standby`
  - `type QueueStats struct{ Name string; Pending, Retry int }`
  - `func SlowQueueDepth(stats []QueueStats) int` — sum Pending+Retry where `strings.HasPrefix(Name, "slow:")`
  - Do **not** put `*asynq.Inspector` on `Scheduler`

Zero `Signal` (`Event == ""`): `ApplyStandby` is a no-op.

- [ ] **Step 1: Failing tests**

```go
package cluster

import (
	"testing"
	"time"
)

func TestApplyStandbyLexAndSleepKeepsZero(t *testing.T) {
	r := NewRegistry()
	now := time.Now()
	for _, id := range []string{"node_c", "node_a", "node_b"} {
		r.Register(id, now)
	}
	ApplyStandby(r, Signal{Event: "wake", CountDelta: 2})
	assertActive(t, r, "node_a", true) // lex first
	assertActive(t, r, "node_b", true)
	assertActive(t, r, "node_c", true)
	ApplyStandby(r, Signal{Event: "sleep", CountDelta: 0})
	assertActive(t, r, "node_a", true)
	assertActive(t, r, "node_b", false)
	assertActive(t, r, "node_c", false)
}

func TestApplyStandbyWakePlusOne(t *testing.T) {
	r := NewRegistry()
	now := time.Now()
	r.Register("node_a", now)
	r.Register("node_b", now)
	r.Register("node_c", now)
	ApplyStandby(r, Signal{Event: "wake", CountDelta: 1})
	assertActive(t, r, "node_a", true)
	assertActive(t, r, "node_b", true)
	assertActive(t, r, "node_c", false)
}

func TestApplyStandbySingleNodeNeverSleeps(t *testing.T) {
	r := NewRegistry()
	r.Register("only", time.Now())
	ApplyStandby(r, Signal{Event: "sleep"})
	assertActive(t, r, "only", true)
}

func TestSlowQueueDepth(t *testing.T) {
	n := SlowQueueDepth([]QueueStats{
		{Name: "fast:dpt_eng", Pending: 99},
		{Name: "slow:dpt_eng", Pending: 3, Retry: 1},
		{Name: "slow:dpt_default", Pending: 2},
	})
	if n != 6 {
		t.Fatalf("depth=%d want 6", n)
	}
}

func TestStandbySubject(t *testing.T) {
	if got := StandbySubject("node_a"); got != "aegis.v1.cluster.node.node_a.standby" {
		t.Fatalf("%q", got)
	}
}

func assertActive(t *testing.T, r *Registry, id string, want bool) {
	t.Helper()
	s, ok := r.Get(id)
	if !ok || s.Active != want {
		t.Fatalf("%s Active=%v ok=%v want %v", id, s.Active, ok, want)
	}
}
```

- [ ] **Step 2: Fail**

```bash
go test -race -count=1 ./internal/cluster/ -run 'ApplyStandby|SlowQueueDepth|StandbySubject'
```

- [ ] **Step 3: Implement apply + depth** (no gatewayd loop yet so tests can pass). Then loop:

`ApplyStandby`: collect online IDs, `sort.Strings`, `want := 1`; if `event=="wake"` `{ want = 1 + CountDelta }`; clamp to `[1, len(ids)]` when `len>0`; `SetActive(id, i < want)`.

`gatewayd` after dispatch server starts (Redis set):

```go
insp := asynq.NewInspector(asynq.RedisClientOpt{Addr: cfg.RedisAddr})
defer insp.Close()
ctrl := cluster.NewStandbyController("cluster", nil)
go func() {
    t := time.NewTicker(30 * time.Second)
    defer t.Stop()
    for {
        select {
        case <-mainCtx.Done():
            return
        case <-t.C:
            names, err := insp.Queues()
            if err != nil {
                log.Printf("standby: queues: %v", err)
                continue
            }
            var stats []cluster.QueueStats
            for _, name := range names {
                info, err := insp.GetQueueInfo(name)
                if err != nil {
                    continue
                }
                stats = append(stats, cluster.QueueStats{Name: name, Pending: info.Pending, Retry: info.Retry})
            }
            depth := cluster.SlowQueueDepth(stats)
            sig := ctrl.Tick(depth, nil)
            cluster.ApplyStandby(reg, sig)
            if sig.Event == "" {
                continue
            }
            // Publish current Active to each online node (idempotent).
            for _, n := range reg.Online() {
                payload, _ := json.Marshal(map[string]bool{"active": n.Active})
                if err := nc.Publish(cluster.StandbySubject(n.NodeID), payload); err != nil {
                    log.Printf("standby: nats %s: %v", n.NodeID, err)
                }
            }
        }
    }
}()
```

Need a `*nats.Conn` for publish. `NewNatsDispatchPublisher` already connects — either export `Conn()` on the publisher or `nats.Connect` once and share. Prefer adding `func (p *NatsDispatchPublisher) PublishRaw(subject string, payload []byte) error` on `internal/queue/worker.go` so gatewayd does not open a second connection. If `pub` is nil (NATS down), still `ApplyStandby` (Dispatcher is source of truth).

Skip the goroutine entirely when `cfg.RedisAddr == ""`.

Do not invent `Scheduler.Inspector`.

- [ ] **Step 4: Pass** `go test -race -count=1 ./internal/cluster/ ./internal/queue/`

- [ ] **Step 5: Commit** `feat(cluster): apply standby targets and tick slow-queue depth`

---

## Task 5: Daemon `active` gate

**Files:**
- Create: `node-daemon/standby_gate.mjs`
- Create: `node-daemon/test-fixtures/standby_active_test.mjs`
- Modify: `node-daemon/daemon.mjs` (import gate; subscribe; drop spawn)

**Interfaces:**
- Consumes: NATS subject `aegis.v1.cluster.node.<nodeId>.standby`, JSON `{active: bool}`
- Produces:
  - `export function standbySubject(nodeId)`
  - `export function parseStandbyPayload(bytes) → {active: boolean}|null`
  - `export function shouldSpawn(active)` — `active !== false`

Default `let active = true`.

- [ ] **Step 1: Failing test**

`node-daemon/test-fixtures/standby_active_test.mjs`:

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseStandbyPayload, shouldSpawn, standbySubject } from '../standby_gate.mjs';

test('subject', () => {
  assert.equal(standbySubject('node_a'), 'aegis.v1.cluster.node.node_a.standby');
});

test('parse', () => {
  assert.deepEqual(parseStandbyPayload(Buffer.from('{"active":false}')), { active: false });
  assert.equal(parseStandbyPayload(Buffer.from('nope')), null);
});

test('shouldSpawn', () => {
  assert.equal(shouldSpawn(true), true);
  assert.equal(shouldSpawn(false), false);
});
```

- [ ] **Step 2:** `node --test node-daemon/test-fixtures/standby_active_test.mjs` → FAIL module not found.

- [ ] **Step 3: Implement `standby_gate.mjs`** then wire `daemon.mjs`:

After `createNatsClient` succeeds, `nc.subscribe(standbySubject(argv['node-id']), { callback })` using the **core** connection (`nats.nc` — confirm `createNatsClient` returns `nc`). On message, `const parsed = parseStandbyPayload(msg.data); if (parsed) active = parsed.active`.

At the start of the dispatch `onMessage` callback, after the subject regex check:

```js
        if (!shouldSpawn(active)) {
          console.warn('aegis-node: dropping dispatch (standby) subject=' + subject);
          return;
        }
```

Do not throw (no NATS redelivery storm).

- [ ] **Step 4:** `node --test node-daemon/test-fixtures/standby_active_test.mjs` PASS.

- [ ] **Step 5: Commit** `feat(daemon): drop dispatch when standby active=false`

---

## Task 6: Regression

**Files:** none new unless a test broke.

- [ ] **Step 1: Run**

```bash
go test -race -count=1 ./internal/auth/ ./internal/queue/ ./internal/cluster/ ./tests/unit/gateway/ ./tests/chaos/
node --test node-daemon/test-fixtures/standby_active_test.mjs
make lint-no-org-names
```

Expected: PASS. Chaos T1 still 202. Dispatcher least-loaded among **Active** nodes. Do **not** add a test named like `TestFairShareWaitP99`.

- [ ] **Step 2: If anything failed, fix in this task; do not silently drop Task 3 `Active: true` fixtures.**

- [ ] **Step 3: Commit only if there are fixes** `test: F9.1 wiring regression green`

No commit if the tree is already green and clean.

---

## Spec coverage (self-review)

| Spec | Task |
|---|---|
| D2 DeptFromGroups / Keycloak `groups` new / Mock backfill / no body field | 1 |
| D3 LaneDeptQueue / env roster+weights / gatewayd Queues | 2 |
| D3a no p99 claim | Global + Task 6 |
| D5 TouchHeartbeat / SetActive / tunnel | 3 |
| D4 ApplyStandby target extras | 4 |
| D6 Inspector constructed in gatewayd, not Scheduler | 4 |
| D6 NATS per-node subject | 4–5 |
| D7 daemon default true, drop spawn | 5 |
| Fail-open table | 1–4 |
| 8h campaign / Tick rewrite / Pick() on worker | **out of scope** |

Placeholder scan: no TBD. `DispatchTask.DeptID` is introduced in Task 1 so Task 1 router compiles. `FairShare.Pick` has no new production caller (D3a).
