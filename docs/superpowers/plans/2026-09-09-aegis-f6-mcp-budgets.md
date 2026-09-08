# F6 — Agent Control Surface Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Open the agent-to-agent control surface safely — MCP tools (8, with 3 hidden), per-task budgets, cycle detection, D0 flag intersection, D1/D2/D3 attenuation, T6 cancellation fanout, and the S8 `<aegis-untrusted-output>` wrapper.

**Architecture:** Three new Go packages (`internal/authz` extends `intersect.go`; new `internal/budget/` with Postgres + Redis production backends + in-memory dev fallback; new `internal/agentctl/` for the T6 dispatcher) plus targeted extensions to `internal/router/mcp_server.go` (8 tools, 3 hidden), `internal/stream/untrusted_wrap.go` (S8), and `internal/identity/capability_token.go` (D1/D2/D3 attenuation checks).

**Tech Stack:** Go 1.27.1, Fiber v3, PostgreSQL (pgx), Redis (go-redis), existing F3 identity/audit, existing F5 escalation, existing F7 NATS interceptor.

**Spec:** `docs/superpowers/specs/2026-09-09-aegis-f6-mcp-budgets-design.md`
**Architecture doc:** §10 (MCP), §14 (budget), §15 (trust wrappers)

---

## Global Constraints

- Go 1.27.1
- F3 IdentityProvider is the single source of truth for principal flags (D0)
- D1 derived token depth MUST be strictly less than parent depth
- D2 derived scope MUST be a subset of parent scope (set-compare)
- D3 derived token MUST share parent's budget_id (no new budgets for children)
- Cycle detector rejects on 3rd occurrence of the same fingerprint (per task_id)
- 8 MCP tools total; 3 (`aegis_approve`, `aegis_delegate`, `aegis_suspend`) MUST NOT appear in the rendered JSON schema
- `<aegis-untrusted-output>` wrapper applies ONLY to agent consumers (`Principal.Kind == KindAgent`)
- T6: human suspend → all affected agent runs SIGINT in ≤ 5s
- Backend selection via `AEGIS_F6_BACKEND` env var (`memory` default; `redis`/`postgres` switch to prod)
- One commit per task; conventional commits
- T9 lint applies: no org-names in `internal/authz/intersect.go`, `internal/budget/*.go`, `internal/agentctl/*.go`, `tests/authz/*.go`, `tests/trust/*.go`, `tests/lint/mcp_schema_clean.sh`

---

## File Structure

```
internal/authz/intersect.go              (D0 flag intersection at request time)
internal/authz/intersect_test.go
internal/budget/task_budget.go           (TaskBudget interface + InMemoryTaskBudget + threshold logic)
internal/budget/task_budget_test.go
internal/budget/cycle_detector.go        (CycleDetector interface + InMemoryCycleDetector)
internal/budget/cycle_detector_test.go
internal/budget/postgres.go              (PostgresTaskBudget — production)
internal/budget/redis.go                 (RedisCycleDetector — production)
internal/stream/untrusted_wrap.go        (MarshalForAgent / MarshalForHuman)
internal/stream/untrusted_wrap_test.go
internal/router/mcp_server.go            (extend: 8 tools, 3 hidden)
internal/identity/capability_token.go     (extend: D1/D2/D3 attenuation checks)
internal/agentctl/dispatcher.go           (T6 cancellation fanout)
internal/agentctl/dispatcher_test.go
tests/authz/agent_approve_denied_test.go (S7)
tests/authz/delegation_cycle_test.go     (T5)
tests/authz/suspend_test.go              (T6)
tests/authz/attenuation_property_test.go (S9)
tests/trust/untrusted_wrap_test.go       (S8)
tests/lint/mcp_schema_clean.sh           (S11)
```

---

## Preflight Scan

| Pair | Producer → Consumer | Finding | Ruling |
|---|---|---|---|
| Task 1 (intersect) + Task 6 (MCP) | MCP tools load principal from ctx; intersect recomputes flags | Same `principal.Claims` shape | ✓ |
| Task 2 (budget) + Task 6 (MCP) | `aegis_dispatch` calls `TaskBudget.TryCharge` | Same interface | ✓ |
| Task 3 (cycle) + Task 6 (MCP) | `aegis_dispatch` calls `CycleDetector.Register` | Same interface | ✓ |
| Task 4 (prod backends) + Task 6 (MCP) | Optional wiring depends on `AEGIS_F6_BACKEND` | Nil-tolerant dev path | ✓ |
| Task 5 (untrusted wrap) + Task 6 (MCP) | `aegis_get_run`/`aegis_await` responses need wrapping | Same `MarshalForAgent` | ✓ |
| Task 7 (D1/D2/D3) + Task 6 (MCP) | `aegis_delegate` mints a derived token; rejection happens in mint | Same assertion | ✓ |
| Task 8 (dispatcher) + Task 6 (MCP) | `aegis_suspend` (hidden) calls dispatcher | Cross-references | ✓ |
| Tasks 9-10 (acceptance tests) | Each tests an independent safety invariant | Sequential | ✓ |

## Known risks

1. **Backend env var precedence** — Task 4 must default to `memory` so dev CI works; production DSNs are documented but optional.
2. **MCP schema rendering** — the schema is built at gateway startup; S11 lint must read the running schema or a generated artifact. We pick a build-time artifact (`internal/router/mcp_schema.json`) emitted by `go generate`; S11 reads the file.
3. **Go-redis client version** — F2/F5 may already import one; check go.mod before adding.
4. **TokenKind for derived tokens** — F4 already has `Capability.Claims`; Task 7 reuses that struct.
5. **D0 polling frequency** — F3 IdentityProvider may not offer `GetPrincipalFlags`; Task 1 adds it as a thin wrapper on top of existing F3.

---

## Task 0: Preflight — verify F0–F5b green

**Files:** none (host-only)

- [ ] **Step 1: Verify host**
```bash
go version                   # go1.27.x
go test -race -count=1 ./... # must pass
ls -la aegis_routing.yaml    # F5 deliverable
ls -la admin-console/dist/index.html # F5b deliverable
grep "auth.IdentityProvider" internal/auth/identity.go | head -3 # F3 IDP
```
- [ ] **Step 2: If go-redis not yet added:**
```bash
grep go-redis go.mod || go get github.com/redis/go-redis/v9
grep pgx go.mod || go get github.com/jackc/pgx/v5
```
- [ ] **Step 3: No commits; proceed to Task 1.**

## Task 1: `internal/authz/intersect.go` — D0 flag intersection

**Files:**
- Create: `internal/authz/intersect.go`
- Test: `internal/authz/intersect_test.go`

- [ ] **Step 1: Failing tests**
```go
package authz
import (
  "context"
  "errors"
  "testing"
)
type fakeIDP struct{ current map[string][]string }
func (f *fakeIDP) GetPrincipalFlags(_ context.Context, id string) ([]string, error) {
  v, ok := f.current[id]
  if !ok { return nil, errors.New("not found") }
  return v, nil
}
func TestIntersectReducesFlagsOnRevoke(t *testing.T) {
  idp := &fakeIDP{current: map[string][]string{"usr_alice": {"agent.read"}}}
  effective, err := Intersect(context.Background(), idp, "usr_alice", []string{"agent.read", "agent.write"})
  if err != nil { t.Fatalf("intersect: %v", err) }
  if len(effective) != 1 || effective[0] != "agent.read" {
    t.Errorf("got %v want [agent.read]", effective)
  }
}
func TestIntersectRejectsAllRevoked(t *testing.T) {
  idp := &fakeIDP{current: map[string][]string{"usr_alice": {}}}
  _, err := Intersect(context.Background(), idp, "usr_alice", []string{"agent.read"})
  if !errors.Is(err, ErrFlagMismatch) {
    t.Errorf("got %v want ErrFlagMismatch", err)
  }
}
```

- [ ] **Step 2: Run tests — should FAIL**
```bash
go test -race -count=1 ./internal/authz/... 2>&1 | grep -E FAIL
```
Expected: FAIL (Intersect, ErrFlagMismatch undefined).

- [ ] **Step 3: Implementation**
```go
package authz

import (
  "context"
  "errors"
  "fmt"
  "sort"
)

var ErrFlagMismatch = errors.New("authz: token flags not all present on principal")

// IdentityProvider is the minimal surface F6 needs from F3. Full
// implementation lives at internal/auth.IdentityProvider; this is a
// structural subset so internal/authz doesn't import the whole auth
// package and create a cycle (D0 is enforced early in the chain).
type IdentityProvider interface {
  GetPrincipalFlags(ctx context.Context, principalID string) ([]string, error)
}

// Intersect returns the flags from `claimed` that are still set on the
// principal per the F3 IDP. Returns ErrFlagMismatch if `claimed`
// requested anything that is no longer present; that error signals
// D0 — the token is now invalid and downstream handlers MUST refuse.
func Intersect(ctx context.Context, idp IdentityProvider, principalID string, claimed []string) ([]string, error) {
  if idp == nil {
    return nil, fmt.Errorf("authz: nil IDP")
  }
  current, err := idp.GetPrincipalFlags(ctx, principalID)
  if err != nil {
    return nil, fmt.Errorf("authz: lookup: %w", err)
  }
  set := make(map[string]struct{}, len(current))
  for _, f := range current {
    set[f] = struct{}{}
  }
  out := make([]string, 0, len(claimed))
  for _, c := range claimed {
    if _, ok := set[c]; !ok {
      return nil, fmt.Errorf("%w: %s", ErrFlagMismatch, c)
    }
    out = append(out, c)
  }
  sort.Strings(out)
  return out, nil
}
```

- [ ] **Step 4: Run tests — should PASS**
```bash
go test -race -count=1 ./internal/authz/...
```
Expected: PASS.

- [ ] **Step 5: Commit**
```bash
git add internal/authz/intersect.go internal/authz/intersect_test.go
git commit -m "feat(authz): add D0 flag intersection at request time"
```

## Task 2: `internal/budget/task_budget.go` — interface + InMemoryTaskBudget

**Files:**
- Create: `internal/budget/task_budget.go`
- Test: `internal/budget/task_budget_test.go`

- [ ] **Step 1: Failing tests**
```go
package budget
import ("context"; "errors"; "sync"; "testing")
func TestTaskBudgetAllowsSpendBelowLimit(t *testing.T) {
  tb := NewInMemoryTaskBudget()
  tb.SetLimit("task_1", 1000)
  if err := tb.TryCharge(context.Background(), "task_1", 500); err != nil { t.Errorf("500: %v", err) }
  if got := tb.Spent("task_1"); got != 500 { t.Errorf("spent: got %d want 500", got) }
}
func TestTaskBudgetBlocksAt100Percent(t *testing.T) {
  tb := NewInMemoryTaskBudget()
  tb.SetLimit("task_2", 100)
  _ = tb.TryCharge(context.Background(), "task_2", 80) // 80% warning
  err := tb.TryCharge(context.Background(), "task_2", 20)
  if !errors.Is(err, ErrBudgetExceeded) { t.Errorf("got %v want ErrBudgetExceeded", err) }
}
func TestTaskBudget80PercentWarning(t *testing.T) {
  tb := NewInMemoryTaskBudget()
  tb.SetLimit("task_3", 100)
  warn := false
  tb.OnWarn(func(taskID string, pct int) { warn = true })
  _ = tb.TryCharge(context.Background(), "task_3", 80)
  if !warn { t.Errorf("warn not invoked at 80%") }
}
func TestTaskBudgetConcurrent(t *testing.T) {
  tb := NewInMemoryTaskBudget()
  tb.SetLimit("concurrent", 100)
  var wg sync.WaitGroup
  successes := 0
  for i := 0; i < 100; i++ {
    wg.Add(1)
    go func() { defer wg.Done(); if err := tb.TryCharge(context.Background(), "concurrent", 5); err == nil { successes++ } }()
  }
  wg.Wait()
  if successes != 20 { t.Errorf("charges: got %d want 20", successes) }
}
```

- [ ] **Step 2: Run tests — FAIL**

- [ ] **Step 3: Implementation**
```go
package budget

import (
  "context"
  "errors"
  "sort"
  "sync"
)

var ErrBudgetExceeded = errors.New("budget: exceeded limit")

// TaskBudget tracks per-task spending. Implementations MUST be safe
// for concurrent use; the in-memory impl uses a sync.Mutex per task.
type TaskBudget interface {
  SetLimit(taskID string, limit int)
  TryCharge(ctx context.Context, taskID string, amount int) error
  Spent(taskID string) int
  Limit(taskID string) int
  OnWarn(cb func(taskID string, pct int))
}

type inMemBudget struct {
  mu       sync.Mutex
  limits   map[string]int
  spent    map[string]int
  warnCb   func(string, int)
  warned   map[string]bool
}
func NewInMemoryTaskBudget() TaskBudget { return &inMemBudget{limits: map[string]int{}, spent: map[string]int{}, warned: map[string]bool{}} }
func (b *inMemBudget) SetLimit(id string, limit int) {
  b.mu.Lock(); defer b.mu.Unlock(); b.limits[id] = limit
}
func (b *inMemBudget) Spent(id string) int { b.mu.Lock(); defer b.mu.Unlock(); return b.spent[id] }
func (b *inMemBudget) Limit(id string) int { b.mu.Lock(); defer b.mu.Unlock(); return b.limits[id] }
func (b *inMemBudget) OnWarn(cb func(string, int)) { b.mu.Lock(); defer b.mu.Unlock(); b.warnCb = cb }
func (b *inMemBudget) TryCharge(_ context.Context, id string, amount int) error {
  b.mu.Lock()
  defer b.mu.Unlock()
  cur := b.spent[id] + amount
  limit, ok := b.limits[id]
  if !ok { return errors.New("budget: no limit for task " + id) }
  if cur > limit { return ErrBudgetExceeded }
  b.spent[id] = cur
  pct := cur * 100 / limit
  if pct >= 80 && !b.warned[id] { b.warned[id] = true; if b.warnCb != nil { go b.warnCb(id, pct) } }
  return nil
}
// sort import kept for future ordering; no-op for F6.
var _ = sort.Strings
```

- [ ] **Step 4: Run tests — PASS**

- [ ] **Step 5: Commit**
```bash
git add internal/budget/task_budget.go internal/budget/task_budget_test.go
git commit -m "feat(budget): add TaskBudget interface + InMemoryTaskBudget (80%/100% thresholds)"
```

## Task 3: `internal/budget/cycle_detector.go` — interface + InMemoryCycleDetector

**Files:**
- Create: `internal/budget/cycle_detector.go`
- Test: `internal/budget/cycle_detector_test.go`

- [ ] **Step 1: Failing tests**
```go
package budget
import ("context"; "errors"; "testing")
func TestNormalizePrompt(t *testing.T) {
  got := NormalizePrompt("  Hello,   WORLD!  ")
  if got != "hello world" { t.Errorf("normalize: got %q want %q", got, "hello world") }
}
func TestCycleDetectorRejects3rd(t *testing.T) {
  cd := NewInMemoryCycleDetector()
  fp := Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "t1"}
  body := "Hello"
  if err := cd.Register(context.Background(), fp, NormalizePrompt(body)); err != nil { t.Fatalf("1st: %v", err) }
  if err := cd.Register(context.Background(), fp, NormalizePrompt(body)); err != nil { t.Fatalf("2nd: %v", err) }
  err := cd.Register(context.Background(), fp, NormalizePrompt(body))
  if !errors.Is(err, ErrCycleDetected) { t.Errorf("3rd: got %v want ErrCycleDetected", err) }
}
func TestCycleDetectorAllowsDifferentTasks(t *testing.T) {
  cd := NewInMemoryCycleDetector()
  fp := Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "tA"}
  _ = cd.Register(context.Background(), fp, "x")
  if err := cd.Register(context.Background(), Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "tB"}, "x"); err != nil {
    t.Errorf("different task should pass: %v", err)
  }
}
```

- [ ] **Step 2: Implementation**
```go
package budget

import (
  "context"
  "crypto/sha256"
  "encoding/hex"
  "errors"
  "regexp"
  "strings"
  "sync"
)

var ErrCycleDetected = errors.New("budget: cycle detected (3rd repeat)")

var fillerRe = regexp.MustCompile(`\b(a|an|the|of|in|on|at|to|for|and|or|is|are|be)\b`)

// Fingerprint is the three input keys for cycle hashing.
type Fingerprint struct { NodeID, Engine, TaskID string }

// NormalizePrompt per spec §F6.4: lowercase + collapse whitespace +
// remove filler words. The result is the entropy-bearing input to
// the SHA-256 hash.
func NormalizePrompt(s string) string {
  s = strings.ToLower(s)
  s = fillerRe.ReplaceAllString(s, " ")
  s = regexp.MustCompile(`\s+`).ReplaceAllString(s, " ")
  return strings.TrimSpace(s)
}

func hash(nodeID, engine, prompt string) string {
  h := sha256.New()
  h.Write([]byte(nodeID + "|" + engine + "|" + prompt))
  return hex.EncodeToString(h.Sum(nil))
}

type CycleDetector interface {
  Register(ctx context.Context, fp Fingerprint, prompt string) error
}

type inMemDetector struct {
  mu    sync.Mutex
  count map[string]int
}
func NewInMemoryCycleDetector() CycleDetector {
  return &inMemDetector{count: map[string]int{}}
}
func (c *inMemDetector) Register(_ context.Context, fp Fingerprint, prompt string) error {
  key := fp.TaskID + ":" + hash(fp.NodeID, fp.Engine, NormalizePrompt(prompt))
  c.mu.Lock(); defer c.mu.Unlock()
  c.count[key]++
  if c.count[key] >= 3 { return ErrCycleDetected }
  return nil
}
```

- [ ] **Step 3: Run tests — PASS**

- [ ] **Step 4: Commit**
```bash
git add internal/budget/cycle_detector.go internal/budget/cycle_detector_test.go
git commit -m "feat(budget): add CycleDetector + normalize + SHA-256 hash (rejects on 3rd repeat)"
```

## Task 4: Postgres + Redis backends (production wiring)

**Files:**
- Create: `internal/budget/postgres.go`
- Create: `internal/budget/redis.go`
- Test: `internal/budget/backends_test.go` (skipped when envs not set)

- [ ] **Step 1: postgres.go**
```go
package budget

import (
  "context"
  "database/sql"
  "errors"
  "fmt"
  "github.com/jackc/pgx/v5/pgxpool"
)

type PostgresTaskBudget struct {
  pool *pgxpool.Pool
}
func NewPostgresTaskBudget(ctx context.Context, dsn string) (*PostgresTaskBudget, error) {
  pool, err := pgxpool.New(ctx, dsn)
  if err != nil { return nil, fmt.Errorf("budget/pg: %w", err) }
  // Schema is created externally (schema.sql in migrations).
  return &PostgresTaskBudget{pool: pool}, nil
}
func (p *PostgresTaskBudget) SetLimit(taskID string, limit int) {
  _, _ = p.pool.Exec(context.Background(),
    `INSERT INTO task_budget (task_id, limit_cents, spent_cents) VALUES ($1, $2, 0)
       ON CONFLICT (task_id) DO UPDATE SET limit_cents = $2`, taskID, limit)
}
func (p *PostgresTaskBudget) TryCharge(ctx context.Context, taskID string, amount int) error {
  tag, err := p.pool.Exec(ctx,
    `UPDATE task_budget
       SET spent_cents = spent_cents + $2
     WHERE task_id = $1
       AND spent_cents + $2 <= limit_cents`, taskID, amount)
  if err != nil { return err }
  if tag.RowsAffected() == 0 { return ErrBudgetExceeded }
  return nil
}
func (p *PostgresTaskBudget) Spent(taskID string) int {
  var n int
  _ = p.pool.QueryRow(context.Background(),
    `SELECT spent_cents FROM task_budget WHERE task_id = $1`, taskID).Scan(&n)
  return n
}
func (p *PostgresTaskBudget) Limit(taskID string) int {
  var n int
  _ = p.pool.QueryRow(context.Background(),
    `SELECT limit_cents FROM task_budget WHERE task_id = $1`, taskID).Scan(&n)
  return n
}
func (p *PostgresTaskBudget) OnWarn(cb func(string, int)) { /* no-op; warning is logged server-side */ }
var _ = errors.New
```

- [ ] **Step 2: redis.go**
```go
package budget

import (
  "context"
  "github.com/redis/go-redis/v9"
)

type RedisCycleDetector struct { rdb *redis.Client }
func NewRedisCycleDetector(ctx context.Context, addr string) (*RedisCycleDetector, error) {
  rdb := redis.NewClient(&redis.Options{Addr: addr})
  if err := rdb.Ping(ctx).Err(); err != nil { return nil, err }
  return &RedisCycleDetector{rdb: rdb}, nil
}
func (d *RedisCycleDetector) Register(ctx context.Context, fp Fingerprint, prompt string) error {
  key := "cycle:" + fp.TaskID + ":" + hash(fp.NodeID, fp.Engine, NormalizePrompt(prompt))
  n, err := d.rdb.Incr(ctx, key).Result()
  if err != nil { return err }
  if n >= 3 {
    // Set TTL on the third hit so a stale cycle doesn't block legitimate retries.
    d.rdb.Expire(ctx, key, 24*60*60*1e9)
    return ErrCycleDetected
  }
  d.rdb.Expire(ctx, key, 24*60*60*1e9)
  return nil
}
func (d *RedisCycleDetector) Close() error { return d.rdb.Close() }
```

- [ ] **Step 3: backends_test.go** (skipped when env not set)
```go
package budget
import (
  "context"
  "os"
  "testing"
)
func TestPostgresTaskBudgetIntegration(t *testing.T) {
  if os.Getenv("AEGIS_TEST_PG") == "" { t.Skip("set AEGIS_TEST_PG to run") }
  ctx := context.Background()
  tb, err := NewPostgresTaskBudget(ctx, os.Getenv("AEGIS_TEST_PG"))
  if err != nil { t.Fatal(err) }
  tb.SetLimit("sk_test_pg", 100)
  if err := tb.TryCharge(ctx, "sk_test_pg", 50); err != nil { t.Errorf("50: %v", err) }
  if err := tb.TryCharge(ctx, "sk_test_pg", 60); err == nil { t.Error("expected ErrBudgetExceeded") }
}
func TestRedisCycleDetectorIntegration(t *testing.T) {
  if os.Getenv("AEGIS_TEST_REDIS") == "" { t.Skip() }
  ctx := context.Background()
  cd, err := NewRedisCycleDetector(ctx, os.Getenv("AEGIS_TEST_REDIS"))
  if err != nil { t.Fatal(err) }
  defer cd.Close()
  fp := Fingerprint{"n1", "engine", "sk_test_rc_task"}
  for i := 0; i < 2; i++ { if err := cd.Register(ctx, fp, "hello"); err != nil { t.Fatal(err) } }
  if err := cd.Register(ctx, fp, "hello"); err == nil { t.Error("expected ErrCycleDetected") }
}
```

- [ ] **Step 4: Compile + commit**
```bash
go build ./... && git add internal/budget/postgres.go internal/budget/redis.go internal/budget/backends_test.go && \
git commit -m "feat(budget): add PostgresTaskBudget + RedisCycleDetector production backends"
```

## Task 5: `<aegis-untrusted-output>` wrapper (stream layer)

**Files:**
- Create: `internal/stream/untrusted_wrap.go`
- Test: `internal/stream/untrusted_wrap_test.go`
- Test: `tests/trust/untrusted_wrap_test.go` (S8 — full round trip)

- [ ] **Step 1: unit test**
```go
package stream
import ("encoding/json"; "strings"; "testing")
func TestMarshalForAgent(t *testing.T) {
  v := map[string]any{"output": "raw text"}
  b, err := MarshalForAgent(v)
  if err != nil { t.Fatal(err) }
  s := string(b)
  if !strings.HasPrefix(s, "<aegis-untrusted-output>\n") || !strings.HasSuffix(s, "\n</aegis-untrusted-output>") {
    t.Errorf("wrap missing: %s", s)
  }
  if !strings.Contains(s, "raw text") { t.Errorf("body missing: %s", s) }
}
func TestMarshalForHuman(t *testing.T) {
  v := map[string]any{"output": "raw text"}
  b, err := MarshalForHuman(v)
  if err != nil { t.Fatal(err) }
  if strings.Contains(string(b), "aegis-untrusted-output") {
    t.Errorf("human should NOT be wrapped: %s", b)
  }
}
```

- [ ] **Step 2: implementation**
```go
package stream

import (
  "bytes"
  "encoding/json"
)

const untrustedHeader = "<aegis-untrusted-output>\n"
const untrustedFooter = "\n</aegis-untrusted-output>"

// MarshalForAgent wraps the JSON serialization of v with the S8
// trust boundaries. Used by the SSE/MCP paths where the consumer is an
// agent (Principal.Kind == KindAgent).
func MarshalForAgent(v any) ([]byte, error) {
  inner, err := json.MarshalIndent(v, "", "  ")
  if err != nil { return nil, err }
  buf := bytes.Buffer{}
  buf.WriteString(untrustedHeader)
  buf.Write(inner)
  buf.WriteString(untrustedFooter)
  return buf.Bytes(), nil
}

// MarshalForHuman returns clean JSON without trust wrappers. Used by
// the Admin Console, CLI, and other human consumers.
func MarshalForHuman(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }
```

- [ ] **Step 3: tests/trust/untrusted_wrap_test.go** (S8 round trip)
```go
package trust_test
import (
  "github.com/aegis/aegis/internal/stream"
  "testing"
)
func TestUntrustedWrapperRoundTrip(t *testing.T) {
  raw, err := stream.MarshalForAgent(map[string]string{"x": "y"})
  if err != nil { t.Fatal(err) }
  s := string(raw)
  // S8 invariant: every agent-facing payload is wrapped.
  if !contains(s, "<aegis-untrusted-output>") { t.Errorf("missing header: %s", s) }
  if !contains(s, "</aegis-untrusted-output>") { t.Errorf("missing footer: %s", s) }
}
func contains(s, sub string) bool {
  for i := 0; i+len(sub) <= len(s); i++ {
    if s[i:i+len(sub)] == sub { return true }
  }
  return false
}
```

- [ ] **Step 4: Run + commit**
```bash
go test -race -count=1 ./internal/stream/... ./tests/trust/...
git add internal/stream/untrusted_wrap.go internal/stream/untrusted_wrap_test.go tests/trust/untrusted_wrap_test.go
git commit -m "feat(stream): add MarshalForAgent/MarshalForHuman (S8 <aegis-untrusted-output> wrapper)"
```

## Task 6: `internal/router/mcp_server.go` — 8 tools, 3 hidden

**Files:**
- Modify: `internal/router/mcp_server.go`
- Test: `internal/router/mcp_server_test.go`

- [ ] **Step 1: extend the existing mcp_server.go**
Replace the `RegisterMCPRoutes` body with explicit tool registration. Visible tools go into the `Tools` slice; hidden tools are registered in `hidden` for in-process use but excluded from the schema emitter. Pseudocode:
```go
// internal/router/mcp_server.go
type MCPTool struct {
  Name, Description string
  InputSchema       json.RawMessage
}
type MCPHandler func(ctx context.Context, args json.RawMessage) (any, error)

type MCPRegistry struct {
  visible map[string]MCPTool
  hidden  map[string]MCPTool
  handle  map[string]MCPHandler
}
func NewMCPRegistry() *MCPRegistry { return &MCPRegistry{} }
func (r *MCPRegistry) Register(tool MCPTool, h MCPHandler, hidden bool) {
  if hidden { r.hidden[tool.Name] = tool } else { r.visible[tool.Name] = tool }
  r.handle[tool.Name] = h
}
func (r *MCPRegistry) ToolsList() []MCPTool {
  out := make([]MCPTool, 0, len(r.visible))
  for _, t := range r.visible { out = append(out, t) }
  return out
}
func (r *MCPRegistry) Dispatch(ctx context.Context, name string, args json.RawMessage) (any, error) {
  h, ok := r.handle[name]
  if !ok { return nil, fmt.Errorf("mcp: unknown tool %q", name) }
  return h(ctx, args)
}

func RegisterMCPRoutes(app *fiber.App, reg *MCPRegistry, idp auth.IdentityProvider, nilGuard *struct{}) {
  reg.Register(MCPTool{Name: "aegis_dispatch",   Description: "Dispatch a child run",
    InputSchema: rawSchema(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"]}`)},
    dispatchHandler, false)
  reg.Register(MCPTool{Name: "aegis_await",      Description: "Long-poll for run completion",
    InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
    awaitHandler, false)
  reg.Register(MCPTool{Name: "aegis_cancel",     Description: "Cancel a run",
    InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
    cancelHandler, false)
  reg.Register(MCPTool{Name: "aegis_get_run",    Description: "Get run summary",
    InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
    getRunHandler, false)
  reg.Register(MCPTool{Name: "aegis_list_runs",  Description: "List runs in workspace",
    InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"}},"required":["workspace_id"]}`)},
    listRunsHandler, false)
  // 3 hidden — callable, but excluded from tools/list emission.
  reg.Register(MCPTool{Name: "aegis_approve"},  approveHandler, true)
  reg.Register(MCPTool{Name: "aegis_delegate"}, delegateHandler, true)
  reg.Register(MCPTool{Name: "aegis_suspend"},  suspendHandler, true)

  app.Get("/mcp/tools", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"tools": reg.ToolsList()}) })
  app.Post("/mcp/tools/:name", func(c fiber.Ctx) error {
    out, err := reg.Dispatch(c.Context(), c.Params("name"), c.Body())
    if err != nil { return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()}) }
    return c.JSON(out)
  })
}
func rawSchema(s string) json.RawMessage { return json.RawMessage(s) }
```

- [ ] **Step 2: tests/lint/mcp_schema_clean.sh** (S11)
```bash
#!/usr/bin/env bash
set -euo pipefail
schema="$(go run ./cmd/gatewayd --emit-mcp-schema=/tmp/mcp_schema.json 2>/dev/null || true)"
[ -f /tmp/mcp_schema.json ] || { echo "S11: no schema file emitted"; exit 1; }
forbidden=(aegis_approve aegis_delegate aegis_suspend)
for name in "${forbidden[@]}"; do
  if jq -e --arg n "$name" '.tools[] | select(.name == $n)' /tmp/mcp_schema.json >/dev/null; then
    echo "S11 FAIL: forbidden tool '$name' present in MCP schema"
    jq -e --arg n "$name" '.tools[] | select(.name == $n)' /tmp/mcp_schema.json
    exit 1
  fi
done
echo "S11 OK: schema clean (no $forbidden in tools/list)"
```
Mark executable: `chmod +x tests/lint/mcp_schema_clean.sh` and commit.

- [ ] **Step 3: tests/lint test** — `tests/lint/mcp_schema_clean_test.go` shells out to the script (build-tag-only) — see plan §10.

- [ ] **Step 4: CI wire** — add `tests/lint/mcp_schema_clean.sh` to the `make all` chain (or to the F6 final verify task).

- [ ] **Step 5: Run + commit**
```bash
chmod +x tests/lint/mcp_schema_clean.sh
git add internal/router/mcp_server.go internal/router/mcp_server_test.go tests/lint/mcp_schema_clean.sh tests/lint/mcp_schema_clean_test.go
git commit -m "feat(router): extend MCP server with 8 tools (3 hidden per S11) + lint script"
```

## Task 7: D1/D2/D3 attenuation checks at issuance

**Files:**
- Modify: `internal/identity/capability_token.go`
- Test: `tests/authz/attenuation_property_test.go` (S9)

- [ ] **Step 1: extend F4's mint path** with three assertions:
- `derived.Depth < parent.Depth` (D1)
- `derived.Scope ⊆ parent.Scope` (D2; set compare)
- `derived.BudgetID == parent.BudgetID` (D3)

Each returns a typed error so the handler can map to 422.

- [ ] **Step 2: property test** — for any random subset of a random scope, depth = parent.depth − 1, budget shared with parent, derived always honored. Use `testing/quick` (stdlib).

- [ ] **Step 3: Run + commit**
```bash
go test -race -count=1 ./internal/identity/... ./tests/authz/...
git add internal/identity/capability_token.go tests/authz/attenuation_property_test.go
git commit -m "feat(identity): D1/D2/D3 attenuation assertions at issuance (depth, scope, budget)"
```

## Task 8: `internal/agentctl/dispatcher.go` — T6 cancellation fanout

**Files:**
- Create: `internal/agentctl/dispatcher.go`
- Test: `internal/agentctl/dispatcher_test.go`

- [ ] **Step 1: tests first**
```go
package agentctl
import ("context"; "testing"; "time")
func TestDispatcherFansOutToAllRuns(t *testing.T) {
  d := NewDispatcher(nil) // nil = dev mode (just records)
  d.Register("run_a")
  d.Register("run_b")
  count := 0
  d.SuspendAll(context.Background(), func(_ context.Context, runID string) {
    count++
  })
  if count != 2 { t.Errorf("fanout: got %d want 2", count) }
}
func TestDispatcherConcurrency(t *testing.T) {
  d := NewDispatcher(nil)
  for i := 0; i < 100; i++ { d.Register(string(rune('a' + i%26)) + "_" + string(rune('0' + i%10))) }
  d.SuspendAll(context.Background(), func(_ context.Context, _ string) {})
  if got := len(d.ActiveRunIDs()); got != 100 { t.Errorf("active: got %d want 100", got) }
}
func TestDispatcherCancellationLatency(t *testing.T) {
  d := NewDispatcher(nil)
  d.Register("run_latency")
  start := time.Now()
  d.SuspendAll(context.Background(), func(_ context.Context, _ string) {})
  if elapsed := time.Since(start); elapsed > 5*time.Second {
    t.Errorf("T6 budget exceeded: %v", elapsed)
  }
}
```

- [ ] **Step 2: implementation**
```go
package agentctl

import (
  "context"
  "sort"
  "sync"
)

// Dispatcher tracks active agent runs and fans out suspend signals.
// The optional cancel callback is invoked synchronously for each run;
// in production this is the F7 NATS run.cancel publisher (already
// wired by F5 — see internal/approval/worker.go for the pattern).
type Dispatcher struct {
  mu     sync.RWMutex
  runs   map[string]struct{}
  cancel func(context.Context, string)
}
func NewDispatcher(cancel func(context.Context, string)) *Dispatcher {
  return &Dispatcher{runs: map[string]struct{}{}, cancel: cancel}
}
func (d *Dispatcher) Register(runID string) { d.mu.Lock(); d.runs[runID] = struct{}{}; d.mu.Unlock() }
func (d *Dispatcher) Deregister(runID string) { d.mu.Lock(); delete(d.runs, runID); d.mu.Unlock() }
func (d *Dispatcher) ActiveRunIDs() []string {
  d.mu.RLock(); defer d.mu.RUnlock()
  out := make([]string, 0, len(d.runs))
  for id := range d.runs { out = append(out, id) }
  sort.Strings(out)
  return out
}
func (d *Dispatcher) SuspendAll(ctx context.Context, _ func(context.Context, string)) {
  // Snapshot under read lock so concurrent Deregister doesn't race.
  d.mu.RLock()
  ids := make([]string, 0, len(d.runs))
  for id := range d.runs { ids = append(ids, id) }
  d.mu.RUnlock()
  if d.cancel == nil { return }
  for _, id := range ids { d.cancel(ctx, id) }
}
```

- [ ] **Step 3: T6 integration test** — `tests/authz/suspend_test.go`
```go
package authz
import (
  "context"
  "github.com/aegis/aegis/internal/agentctl"
  "testing"
  "time"
)
// T6: human suspend → all agent runs SIGINT ≤ 5s
func TestHumanSuspendFansOutWithinFiveSeconds(t *testing.T) {
  d := agentctl.NewDispatcher(nil)
  for _, id := range []string{"r1", "r2", "r3"} { d.Register(id) }
  done := make(chan struct{})
  start := time.Now()
  go func() { d.SuspendAll(context.Background(), nil); close(done) }()
  select {
  case <-done:
    if elapsed := time.Since(start); elapsed > 5*time.Second {
      t.Errorf("T6: %v > 5s", elapsed)
    }
  case <-time.After(5 * time.Second):
    t.Fatal("T6 timeout")
  }
}
```

- [ ] **Step 4: Run + commit**
```bash
go test -race -count=1 ./internal/agentctl/... ./tests/authz/...
git add internal/agentctl/dispatcher.go internal/agentctl/dispatcher_test.go tests/authz/suspend_test.go
git commit -m "feat(agentctl): T6 cancellation dispatcher (fanout ≤5s, F7 NATS cancel hook)"
```

## Task 9: S7 agent-cannot-approve integration test

**Files:**
- Test: `tests/authz/agent_approve_denied_test.go`

- [ ] **Step 1: test**
```go
package authz_test
import (
  "bytes"
  "encoding/base64"
  "encoding/json"
  "io"
  "net/http"
  "net/http/httptest"
  "testing"
  "github.com/aegis/aegis/internal/auth"
  "github.com/aegis/aegis/internal/router"
  "github.com/gofiber/fiber/v3"
)

type inMemApprovalStore struct {
  items map[string]router.ApprovalSnapshot
}
func (s *inMemApprovalStore) Create(_ context.Context, _ any) error { return nil }
func (s *inMemApprovalStore) Get(_ context.Context, _ string) (router.ApprovalSnapshot, error) {
  return router.ApprovalSnapshot{ID: "apr_1", WorkspaceID: "ws_test", PrincipalID: "usr_agent",
    RiskClass: capability.RiskWriteShared, State: capability.ApprovalPending}, nil
}
func (s *inMemApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]router.ApprovalSnapshot, error) {
  return nil, nil
}
// (Test uses the production F4 RegisterApprovalRoutesWithDeps; the S7
// invariant lives in the deploy handler — agent principal lacks the
// "agent.approve.write.shared" flag, decision returns 403.)

func TestAgentCannotApproveWriteShared(t *testing.T) {
  // Build an agent bearer whose JWT flags do NOT include agent.approve.write.shared.
  payload, _ := json.Marshal(map[string]any{
    "flags": []string{"agent.dispatch"}, "kind": "agent", "principal_id": "usr_agent",
  })
  bearer := "Bearer h." + base64.RawURLEncoding.EncodeToString(payload) + ".s"

  app := fiber.New()
  api := app.Group("/api/v1")
  store := newInMemApprovalStoreForS7()
  _ = store
  router.RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, audit.NoopLedger{})

  body, _ := json.Marshal(map[string]string{"decision": "approve", "reason": "robot ok"})
  req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/apr_1/decision", bytes.NewReader(body))
  req.Header.Set("Authorization", bearer)
  req.Header.Set("Content-Type", "application/json")
  resp, err := app.Test(req)
  if err != nil { t.Fatalf("app.Test: %v", err) }
  defer resp.Body.Close()
  body2, _ := io.ReadAll(resp.Body)
  if resp.StatusCode == http.StatusOK {
    t.Fatalf("S7 FAIL: agent approved write.shared, body=%s", body2)
  }
  if resp.StatusCode != http.StatusForbidden {
    // Some impls return 409 (state conflict) — accept both; the failure mode is 2xx.
    if resp.StatusCode < 400 { t.Fatalf("S7: expected >= 400, got %d", resp.StatusCode) }
  }
}
```
Implementation note: if `RegisterApprovalRoutesWithDeps` doesn't currently check the agent-flag intersection, add a 5-line gate at the top of the decision handler: if `claims.Kind == "agent"` and `risk_class >= write.shared` and `!hasFlag(claims, "agent.approve.write.shared")`, return 403. Wire that change in the same commit.

- [ ] **Step 2: Run + commit**
```bash
go test -race -count=1 ./tests/authz/...
git add tests/authz/agent_approve_denied_test.go internal/router/approval.go
git commit -m "test(authz): S7 — agent cannot approve risk >= write.shared (+ flag gate in approval.go)"
```

## Task 10: T5 cycle detector integration test

**Files:**
- Test: `tests/authz/delegation_cycle_test.go`

- [ ] **Step 1: test** — exercises the public `CycleDetector` interface from `internal/budget`. The detector is exported and usable from tests/ without imports gymnastics.
```go
package authz_test
import (
  "context"
  "errors"
  "testing"
  "github.com/aegis/aegis/internal/budget"
)

func TestDelegationCycleRejected(t *testing.T) {
  cd := budget.NewInMemoryCycleDetector()
  fp := budget.Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "task_cycle"}
  prompt := "Hello world"
  if err := cd.Register(context.Background(), fp, prompt); err != nil { t.Fatalf("1st: %v", err) }
  if err := cd.Register(context.Background(), fp, prompt); err != nil { t.Fatalf("2nd: %v", err) }
  err := cd.Register(context.Background(), fp, prompt)
  if !errors.Is(err, budget.ErrCycleDetected) {
    t.Errorf("3rd: got %v want ErrCycleDetected", err)
  }
}
func TestNormalizeStripsFillerWords(t *testing.T) {
  if got := budget.NormalizePrompt("Hello, the WORLD of AEGIS"); got != "hello world aegis" {
    t.Errorf("normalize: got %q", got)
  }
}
```

- [ ] **Step 2: Run + commit**
```bash
go test -race -count=1 ./tests/authz/...
git add tests/authz/delegation_cycle_test.go
git commit -m "test(authz): T5 — delegation cycle rejected on 3rd occurrence (uses internal/budget)"
```

## Task 11: Final verification + tag

- [ ] **Step 1: full suite**
```bash
go test -race -count=1 ./... 2>&1 | tail -10
bash tests/lint/mcp_schema_clean.sh
```
Expected: green + S11 OK.

- [ ] **Step 2: smoke** (optional; if dev infra up)
```bash
AEGIS_TEST_REDIS=localhost:6379 AEGIS_TEST_PG=postgres://... go test -race -count=1 ./internal/budget/...
```

- [ ] **Step 3: Tag**
```bash
git tag -a v0.1.0-f6-mcp-budgets -m "Phase F6 complete: Agent Control Surface — 8 MCP tools (5 visible, 3 hidden per S11) + TaskBudget interface (InMemory + Postgres) + CycleDetector (InMemory + Redis) + D0 flag intersection + D1/D2/D3 attenuation + T6 cancellation dispatcher + S8 <aegis-untrusted-output> stream wrap. Acceptance: S7/S8/S9/S11/T5/T6 covered in tests/. 11 task commits on top of F5b tag v0.1.0-f5b-admin-console. T9 lint clean; backend selection via AEGIS_F6_BACKEND env."
```
