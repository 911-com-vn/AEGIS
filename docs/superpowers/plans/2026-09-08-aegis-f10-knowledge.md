# AEGIS Phase F10 — Knowledge Plane Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship a pluggable Knowledge Plane (Noop default, Guarded fail-open, HashEmbedder, pgvector) that Step 0-grounds `POST /api/v1/runs` without ever failing dispatch (T1).

**Architecture:** `knowledge.Provider` (Retrieve / Ingest / Health) with a Guarded decorator that re-reads `AEGIS_KNOWLEDGE`, enforces 150/400ms deadlines, and trips a 5-failure / 60s circuit. Gateway `RegisterRoutes` copies `JoinGrounding` into `DispatchTask.Context["grounding"]` and ignores Retrieve errors. Pg is opt-in via `AEGIS_PG_DSN`; embeddings are local SHA-256 floats, not a network model.

**Tech Stack:** Go 1.27.1, Fiber v3, pgx/v5, pgvector-go, testcontainers (integration-tagged only).

**Spec:** [`docs/superpowers/specs/2026-09-08-aegis-f10-knowledge-design.md`](../specs/2026-09-08-aegis-f10-knowledge-design.md) and [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F10.
**Architecture companion:** [`docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §16, §17, §19.1.

## Global Constraints

- **Working directory:** repo root. Paths below are relative to it.
- **Isolation (D8):** branch `feat/f10-knowledge` (worktree at execution). Touch only the files in the file map. Do **not** stage `docs/architecture/`, `node-daemon/node_modules/`, `docs/superpowers/specs/2026-09-07-aegis-f7-interceptors.md`, `internal/router/capability.go`, `tests/unit/gateway/capability_endpoint_test.go`, or other F3/F6/capability WIP.
- **Commit cadence:** one conventional commit per task (`feat:`, `test:`, `docs:`).
- **T9:** no org tokens (`super_app`, `911sd`, `sd911`, `crm_orders`, …) under `internal/knowledge/` or `tests/`.
- **S1:** this slice does not spawn agent CLIs; do not add dangerous-permission flags.
- **TDD:** red → green → refactor → commit. Do not write implementation before the failing test.
- **Kill switch (D4):** `AEGIS_KNOWLEDGE=off` is re-read on every Retrieve inside Guarded. Construction (`NewFromEnv`) must **not** read this flag.
- **Fail-open:** Retrieve returns `[]Snippet, nil` on timeout, cancel, inner error, circuit open, panic, or kill switch. HTTP `/runs` ignores the error.
- **No XML wrapper** in `Context["grounding"]`. F7 `appendContext` adds `<aegis-context>` later.
- **Dispatch does not Ingest (D3).**
- **Pg tests (D9):** `//go:build integration` so fast CI (`go test -race -count=1 ./...`) never compiles them. Fast CI has Docker and does not pass `-short`.
- **Typed-nil trap (D10):** when `RegisterRoutes` takes `queue.Enqueuer`, a `*queue.Scheduler` nil pointer stuffed into the interface is **not** `== nil`. `NewApp` must pass a true nil interface (see Task 5).
- **Do not** implement auto-compound, decay, Redis cache, TurnEvent ingest, four-vault product logic, or F7 injection.

## File map

| Path | Task | Role |
|---|---|---|
| `internal/knowledge/provider.go` | 1 | Types + `Provider` |
| `internal/knowledge/noop.go` | 1 | Default provider |
| `internal/knowledge/join.go` | 1 | `JoinGrounding` |
| `internal/knowledge/noop_test.go` | 1 | Noop unit tests |
| `internal/knowledge/join_test.go` | 1 | Join unit tests |
| `internal/knowledge/guard.go` | 2 | Kill switch, deadline, circuit, recover |
| `internal/knowledge/guard_test.go` | 2 | Guarded unit tests |
| `internal/knowledge/redactor.go` | 3 | PII denylist |
| `internal/knowledge/redactor_test.go` | 3 | email / card / `sk-` / `ghp_` |
| `internal/knowledge/embed.go` | 3 | `HashEmbedder` |
| `internal/knowledge/embed_test.go` | 3 | stable hash, len 1536, no NaN |
| `db/migrations/0008_knowledge_records.sql` | 4 | Schema |
| `internal/knowledge/pg.go` | 4 | `PgProvider` |
| `internal/knowledge/pg_test.go` | 4 | `//go:build integration` |
| `internal/queue/scheduler.go` | 5 | add `Enqueuer` |
| `internal/router/http_router.go` | 5 | signature + Step 0 |
| `cmd/gateway/main.go` | 5–6 | arity in Task 5; `NewFromEnv` in Task 6 |
| `tests/unit/gateway/http_router_test.go` | 5 | extra nil + grounding happy path |
| `tests/chaos/knowledge_down_test.go` | 5 | T1 |
| `internal/knowledge/construct.go` | 6 | `NewFromEnv` |
| `internal/knowledge/construct_test.go` | 6 | no-DSN / bad-DSN |

---

## Task 0: Preflight — branch, leave dirty unrelated files alone

**Files:** none

- [ ] **Step 1: Confirm Go**

```bash
go version
```

Expected: `go1.27` (module is `go 1.27.1`).

- [ ] **Step 2: Create / enter `feat/f10-knowledge`** via `using-git-worktrees`. Do not commit unrelated `??` / `M` paths listed in Global Constraints.

- [ ] **Step 3: Baseline**

```bash
go test -race -count=1 ./internal/knowledge/... ./internal/queue/... ./internal/router/... ./tests/unit/gateway/... ./tests/chaos/...
```

Expected: `internal/knowledge` has only `.gitkeep` so that package may report "no Go files". Other packages pass. Do not "fix" F4/capability failures by staging those files.

- [ ] **Step 4: No commit.**

---

## Task 1: Types + Noop + `JoinGrounding`

**Files:**
- Create: `internal/knowledge/provider.go`
- Create: `internal/knowledge/noop.go`
- Create: `internal/knowledge/join.go`
- Test: `internal/knowledge/noop_test.go`
- Test: `internal/knowledge/join_test.go`

**Interfaces:**
- Consumes: nothing
- Produces:
  - `type Provider interface { Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error); Ingest(ctx context.Context, rec Record) error; Health(ctx context.Context) Health }`
  - `type Noop struct{}` implementing `Provider`
  - `func JoinGrounding(snippets []Snippet) string`
  - Types: `RetrieveQuery`, `Snippet`, `Record`, `Health` exactly as spec

- [ ] **Step 1: Write the failing tests**

File: `internal/knowledge/noop_test.go`

```go
package knowledge

import (
	"context"
	"testing"
)

func TestNoopRetrieveEmpty(t *testing.T) {
	var n Noop
	got, err := n.Retrieve(context.Background(), RetrieveQuery{Query: "anything"})
	if err != nil {
		t.Fatalf("Retrieve err %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("len=%d want 0", len(got))
	}
}

func TestNoopIngestNil(t *testing.T) {
	var n Noop
	if err := n.Ingest(context.Background(), Record{WorkspaceID: "ws_a", Vault: "wiki", Body: "hello"}); err != nil {
		t.Fatalf("Ingest err %v", err)
	}
}

func TestNoopHealthOK(t *testing.T) {
	var n Noop
	h := n.Health(context.Background())
	if !h.OK || h.LatencyP95Ms != 0 {
		t.Fatalf("Health=%+v", h)
	}
}

var _ Provider = (*Noop)(nil)
```

File: `internal/knowledge/join_test.go`

```go
package knowledge

import (
	"strings"
	"testing"
)

func TestJoinGroundingEmpty(t *testing.T) {
	if got := JoinGrounding(nil); got != "" {
		t.Fatalf("nil: %q", got)
	}
	if got := JoinGrounding([]Snippet{}); got != "" {
		t.Fatalf("empty: %q", got)
	}
}

func TestJoinGroundingTwoSnippets(t *testing.T) {
	got := JoinGrounding([]Snippet{
		{Text: "alpha"},
		{Text: "beta"},
	})
	want := "alpha\n---\nbeta"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if strings.Contains(got, "<aegis-context>") {
		t.Fatal("must not wrap with aegis-context")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
go test -race -count=1 ./internal/knowledge/
```

Expected: FAIL (undefined types / `JoinGrounding`).

- [ ] **Step 3: Write minimal implementation**

File: `internal/knowledge/provider.go`

```go
package knowledge

import (
	"context"
	"time"
)

type RetrieveQuery struct {
	WorkspaceID  string
	Query        string
	FilesInScope []string
	Vaults       []string
	BudgetTokens int
	Deadline     time.Duration
}

type Snippet struct {
	Text       string
	Vault      string
	Source     string
	Confidence float64
	Tokens     int
}

type Record struct {
	WorkspaceID string
	Vault       string
	Body        string
	Source      string
	Confidence  float64
}

type Health struct {
	OK           bool
	LatencyP95Ms int
}

type Provider interface {
	Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error)
	Ingest(ctx context.Context, rec Record) error
	Health(ctx context.Context) Health
}
```

File: `internal/knowledge/noop.go`

```go
package knowledge

import "context"

type Noop struct{}

func (Noop) Retrieve(context.Context, RetrieveQuery) ([]Snippet, error) { return nil, nil }
func (Noop) Ingest(context.Context, Record) error                       { return nil }
func (Noop) Health(context.Context) Health {
	return Health{OK: true, LatencyP95Ms: 0}
}
```

File: `internal/knowledge/join.go`

```go
package knowledge

import "strings"

func JoinGrounding(snippets []Snippet) string {
	if len(snippets) == 0 {
		return ""
	}
	parts := make([]string, len(snippets))
	for i, s := range snippets {
		parts[i] = s.Text
	}
	return strings.Join(parts, "\n---\n")
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test -race -count=1 ./internal/knowledge/
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/knowledge/provider.go internal/knowledge/noop.go internal/knowledge/join.go \
  internal/knowledge/noop_test.go internal/knowledge/join_test.go
git commit -m "feat(knowledge): add Provider types, Noop, and JoinGrounding"
```

---

## Task 2: Guarded decorator

**Files:**
- Create: `internal/knowledge/guard.go`
- Test: `internal/knowledge/guard_test.go`

**Interfaces:**
- Consumes: `Provider`, `Noop`, `RetrieveQuery` from Task 1
- Produces: `func NewGuarded(inner Provider, now func() time.Time) *Guarded`
  - `now == nil` → `time.Now`
  - nil inner → `&Noop{}`
  - Retrieve: kill switch / circuit / deadline (goroutine + `select`) / recover → `[] , nil`
  - Ingest: pass-through; recover panic → error
  - Health: kill switch off → `{OK:true,0}` without inner; else `inner.Health`
  - Circuit: 5 consecutive Retrieve failures → open 60s; success in half-open closes; failures while open do not extend the window

- [ ] **Step 1: Write the failing test**

File: `internal/knowledge/guard_test.go`

```go
package knowledge

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type stub struct {
	retrieve func(ctx context.Context, q RetrieveQuery) ([]Snippet, error)
	ingest   func(ctx context.Context, rec Record) error
	health   func(ctx context.Context) Health
	calls    atomic.Int32
}

func (s *stub) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	s.calls.Add(1)
	if s.retrieve != nil {
		return s.retrieve(ctx, q)
	}
	return nil, nil
}
func (s *stub) Ingest(ctx context.Context, rec Record) error {
	s.calls.Add(1)
	if s.ingest != nil {
		return s.ingest(ctx, rec)
	}
	return nil
}
func (s *stub) Health(ctx context.Context) Health {
	s.calls.Add(1)
	if s.health != nil {
		return s.health(ctx)
	}
	return Health{OK: true}
}

func TestGuardedKillSwitchSkipsInner(t *testing.T) {
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		t.Fatal("inner must not run")
		return nil, nil
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "OFF")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if inner.calls.Load() != 0 {
		t.Fatalf("inner calls=%d", inner.calls.Load())
	}
}

func TestGuardedDeadline(t *testing.T) {
	inner := &stub{retrieve: func(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
		time.Sleep(200 * time.Millisecond)
		return []Snippet{{Text: "late"}}, nil
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	start := time.Now()
	got, err := g.Retrieve(context.Background(), RetrieveQuery{
		Query:    "q",
		Deadline: 50 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if elapsed > 150*time.Millisecond {
		t.Fatalf("deadline not enforced: %s", elapsed)
	}
}

func TestGuardedCircuitOpensAfterFiveFailures(t *testing.T) {
	var now atomic.Int64
	clock := func() time.Time { return time.Unix(now.Load(), 0) }
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		return nil, errors.New("down")
	}}
	g := NewGuarded(inner, clock)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	for i := 0; i < 5; i++ {
		_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	}
	if inner.calls.Load() != 5 {
		t.Fatalf("calls after 5=%d", inner.calls.Load())
	}
	_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if inner.calls.Load() != 5 {
		t.Fatalf("circuit should skip inner, calls=%d", inner.calls.Load())
	}
	now.Store(61)
	_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if inner.calls.Load() != 6 {
		t.Fatalf("half-open should call inner, calls=%d", inner.calls.Load())
	}
}

func TestGuardedPanicReturnsEmpty(t *testing.T) {
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		panic("boom")
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}

func TestGuardedHealthOffDoesNotCallInner(t *testing.T) {
	inner := &stub{health: func(context.Context) Health {
		t.Fatal("inner health")
		return Health{}
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "off")
	h := g.Health(context.Background())
	if !h.OK || h.LatencyP95Ms != 0 {
		t.Fatalf("%+v", h)
	}
}

func TestGuardedIngestStillRunsWhenCircuitOpen(t *testing.T) {
	var now atomic.Int64
	clock := func() time.Time { return time.Unix(now.Load(), 0) }
	inner := &stub{
		retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
			return nil, errors.New("down")
		},
	}
	g := NewGuarded(inner, clock)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	for i := 0; i < 5; i++ {
		_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	}
	inner.calls.Store(0)
	if err := g.Ingest(context.Background(), Record{Body: "x"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("ingest calls=%d", inner.calls.Load())
	}
}

func TestGuardedNilInnerIsNoop(t *testing.T) {
	g := NewGuarded(nil, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test -race -count=1 ./internal/knowledge/ -run Guarded
```

Expected: FAIL (`NewGuarded` undefined).

- [ ] **Step 3: Write minimal implementation**

File: `internal/knowledge/guard.go`

```go
package knowledge

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

type Guarded struct {
	inner Provider
	now   func() time.Time

	mu          sync.Mutex
	failures    int
	openedAt    time.Time
	circuitOpen bool
}

func NewGuarded(inner Provider, now func() time.Time) *Guarded {
	if inner == nil {
		inner = Noop{}
	}
	if now == nil {
		now = time.Now
	}
	return &Guarded{inner: inner, now: now}
}

func knowledgeOff() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_KNOWLEDGE")), "off")
}

func (g *Guarded) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	if knowledgeOff() {
		return nil, nil
	}
	if g.blocked() {
		return nil, nil
	}
	deadline := q.Deadline
	if deadline <= 0 {
		deadline = 150 * time.Millisecond
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	type outcome struct {
		snips []Snippet
		err   error
		panic any
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				ch <- outcome{panic: rec}
			}
		}()
		s, e := g.inner.Retrieve(ctx, q)
		ch <- outcome{snips: s, err: e}
	}()

	select {
	case out := <-ch:
		if out.panic != nil || out.err != nil || ctx.Err() != nil {
			g.record(false)
			return nil, nil
		}
		g.record(true)
		return out.snips, nil
	case <-ctx.Done():
		g.record(false)
		return nil, nil
	}
}

func (g *Guarded) Ingest(ctx context.Context, rec Record) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("ingest panic: %v", rec)
		}
	}()
	return g.inner.Ingest(ctx, rec)
}

func (g *Guarded) Health(ctx context.Context) Health {
	if knowledgeOff() {
		return Health{OK: true, LatencyP95Ms: 0}
	}
	return g.inner.Health(ctx)
}

func (g *Guarded) blocked() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.circuitOpen {
		return false
	}
	if g.now().Sub(g.openedAt) >= 60*time.Second {
		return false // half-open: allow one inner call
	}
	return true
}

func (g *Guarded) record(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		g.failures = 0
		g.circuitOpen = false
		return
	}
	if g.circuitOpen && g.now().Sub(g.openedAt) < 60*time.Second {
		return // failures while open do not extend the window
	}
	g.failures++
	if g.failures >= 5 {
		g.circuitOpen = true
		g.openedAt = g.now()
	}
}

var _ Provider = (*Guarded)(nil)
```

Notes for the implementer:

- Deadline **must** be a `select` against `ctx.Done()`, not a synchronous inner call. Inner that `Sleep`s past the deadline must not block Retrieve for the full sleep (see `TestGuardedDeadline`).
- `TestGuardedCircuitOpensAfterFiveFailures` uses unix seconds 0 then 61, so `now()` must be the injected clock for **both** `blocked` and `record`.
- Kill switch uses `t.Setenv` — re-read env every call, do not cache at `NewGuarded`.

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test -race -count=1 ./internal/knowledge/
```

Expected: PASS. If `TestGuardedDeadline` flakes on a slow machine, keep the 150ms upper bound (it is 3× the 50ms deadline, not the inner 200ms sleep).

- [ ] **Step 5: Commit**

```bash
git add internal/knowledge/guard.go internal/knowledge/guard_test.go
git commit -m "feat(knowledge): add Guarded kill switch, deadline, and circuit"
```

---

## Task 3: Redactor + HashEmbedder

**Files:**
- Create: `internal/knowledge/redactor.go`
- Create: `internal/knowledge/embed.go`
- Test: `internal/knowledge/redactor_test.go`
- Test: `internal/knowledge/embed_test.go`

**Interfaces:**
- Consumes: nothing from Guarded
- Produces:
  - `func Blocked(body string) bool` — case-insensitive; skip ingest when true
  - `type Embedder interface { Embed(text string) []float32 }`
  - `type HashEmbedder struct{}` — `Embed` length 1536, L2-normalized, no HTTP

Redactor patterns (spec, subset of arch §19.1):

- Email: `\b[^@\s]+@[^@\s]+\.[^@\s]+\b`
- Card: `\b(?:\d[ -]*?){13,19}\b`
- Secret: `\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`

HashEmbedder algorithm (D7):

1. For `i = 0, 1, …` SHA-256(`utf8(text) || uint32le(i)`) until ≥ 6144 bytes.
2. First 6144 bytes → 1536 little-endian float32.
3. L2-normalize; if norm == 0 return `[1, 0, 0, …]`.

- [ ] **Step 1: Write the failing tests**

File: `internal/knowledge/redactor_test.go`

```go
package knowledge

import "testing"

func TestBlockedPII(t *testing.T) {
	cases := []struct {
		body    string
		blocked bool
	}{
		{"contact me at ada@example.com please", true},
		{"card 4111 1111 1111 1111 on file", true},
		{"token sk-abcdefghijklmnopqrst", true},
		{"github ghp_abcdefghijklmnopqrst", true},
		{"The orders table needs a composite index.", false},
	}
	for _, tc := range cases {
		if got := Blocked(tc.body); got != tc.blocked {
			t.Errorf("%q: blocked=%v want %v", tc.body, got, tc.blocked)
		}
	}
}
```

File: `internal/knowledge/embed_test.go`

```go
package knowledge

import (
	"math"
	"testing"
)

func TestHashEmbedderStableAndSized(t *testing.T) {
	var h HashEmbedder
	a := h.Embed("hello grounding")
	b := h.Embed("hello grounding")
	c := h.Embed("other text")
	if len(a) != 1536 || len(b) != 1536 || len(c) != 1536 {
		t.Fatalf("len a=%d b=%d c=%d", len(a), len(b), len(c))
	}
	same := true
	diff := false
	var sum float64
	for i := range a {
		if math.IsNaN(float64(a[i])) {
			t.Fatalf("NaN at %d", i)
		}
		if a[i] != b[i] {
			same = false
		}
		if a[i] != c[i] {
			diff = true
		}
		sum += float64(a[i]) * float64(a[i])
	}
	if !same {
		t.Fatal("same input produced different vectors")
	}
	if !diff {
		t.Fatal("different inputs produced identical vectors")
	}
	norm := math.Sqrt(sum)
	if math.Abs(norm-1) > 1e-4 {
		t.Fatalf("L2 norm %v want ~1", norm)
	}
}

var _ Embedder = HashEmbedder{}
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
go test -race -count=1 ./internal/knowledge/ -run 'Blocked|HashEmbedder'
```

Expected: FAIL (`Blocked` / `HashEmbedder` undefined).

- [ ] **Step 3: Write minimal implementation**

File: `internal/knowledge/redactor.go`

```go
package knowledge

import "regexp"

var (
	reEmail  = regexp.MustCompile(`(?i)\b[^@\s]+@[^@\s]+\.[^@\s]+\b`)
	reCard   = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reSecret = regexp.MustCompile(`(?i)\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`)
)

func Blocked(body string) bool {
	return reEmail.MatchString(body) || reCard.MatchString(body) || reSecret.MatchString(body)
}
```

File: `internal/knowledge/embed.go`

```go
package knowledge

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
)

const embedDim = 1536

type Embedder interface {
	Embed(text string) []float32
}

type HashEmbedder struct{}

func (HashEmbedder) Embed(text string) []float32 {
	need := embedDim * 4
	buf := make([]byte, 0, need+sha256.Size)
	prefix := []byte(text)
	var i uint32
	for len(buf) < need {
		h := sha256.New()
		h.Write(prefix)
		var ctr [4]byte
		binary.LittleEndian.PutUint32(ctr[:], i)
		h.Write(ctr[:])
		buf = append(buf, h.Sum(nil)...)
		i++
	}
	vec := make([]float32, embedDim)
	for j := 0; j < embedDim; j++ {
		bits := binary.LittleEndian.Uint32(buf[j*4 : j*4+4])
		vec[j] = math.Float32frombits(bits)
	}
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	norm := math.Sqrt(sum)
	if norm == 0 || math.IsNaN(norm) {
		out := make([]float32, embedDim)
		out[0] = 1
		return out
	}
	for j := range vec {
		vec[j] = float32(float64(vec[j]) / norm)
	}
	return vec
}
```

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test -race -count=1 ./internal/knowledge/
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/knowledge/redactor.go internal/knowledge/redactor_test.go \
  internal/knowledge/embed.go internal/knowledge/embed_test.go
git commit -m "feat(knowledge): add ingest redactor and HashEmbedder"
```

---

## Task 4: Migration + PgProvider (integration-tagged)

**Files:**
- Create: `db/migrations/0008_knowledge_records.sql`
- Create: `internal/knowledge/pg.go`
- Test: `internal/knowledge/pg_test.go` (`//go:build integration`)

**Interfaces:**
- Consumes: `Provider`, `Record`, `RetrieveQuery`, `HashEmbedder`, `Blocked`, `Embedder`
- Produces: `func NewPgProvider(ctx context.Context, dsn string, embed Embedder) (*PgProvider, error)`
  - nil embed → `HashEmbedder{}`
  - `Ingest` calls `Blocked`; if true, return nil and insert 0 rows
  - token_count = `len([]rune(body))/4`, min 1 if body non-empty
  - confidence 0 → 1.0
  - Retrieve: embed query, cosine k-NN `LIMIT 20`, then drop rows until `SUM(token_count) <= BudgetTokens` (0 → 1200)
  - `FilesInScope` ignored
  - empty `Vaults` → all vaults
  - Health: `SELECT 1`; `LatencyP95Ms` always 0
  - `func (p *PgProvider) Close()` for tests (not on `Provider`)

- [ ] **Step 1: Add deps + write the failing integration test**

```bash
go get github.com/pgvector/pgvector-go
go get github.com/testcontainers/testcontainers-go
go get github.com/testcontainers/testcontainers-go/modules/postgres
```

File: `db/migrations/0008_knowledge_records.sql`

```sql
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS knowledge_records (
  id            BIGSERIAL PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  vault         TEXT NOT NULL CHECK (vault IN ('chat','skill','wiki','codegraph')),
  body          TEXT NOT NULL,
  source        TEXT,
  embedding     vector(1536) NOT NULL,
  confidence    DOUBLE PRECISION NOT NULL DEFAULT 1.0,
  token_count   INT NOT NULL DEFAULT 0,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX knowledge_records_ws_vault_idx
  ON knowledge_records (workspace_id, vault);
CREATE INDEX knowledge_records_embedding_idx
  ON knowledge_records USING hnsw (embedding vector_cosine_ops);
```

File: `internal/knowledge/pg_test.go`

```go
//go:build integration

package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestPgRetrieveNearestAndPIISkip(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	ctr, err := postgres.Run(ctx, "pgvector/pgvector:pg16",
		postgres.WithDatabase("aegis"),
		postgres.WithUsername("aegis"),
		postgres.WithPassword("aegis"),
	)
	if err != nil {
		t.Skipf("postgres container: %v", err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	sqlBytes, err := os.ReadFile(findMigration(t))
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewPgProvider(ctx, dsn, HashEmbedder{})
	if err != nil {
		t.Fatalf("NewPgProvider: %v", err)
	}
	t.Cleanup(func() { p.Close() })
	if _, err := p.pool.Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "composite index on orders created_at",
		Source:      "run_1",
	}); err != nil {
		t.Fatalf("ingest a: %v", err)
	}
	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "unrelated gardening advice about roses",
		Source:      "run_2",
	}); err != nil {
		t.Fatalf("ingest b: %v", err)
	}

	snips, err := p.Retrieve(ctx, RetrieveQuery{
		WorkspaceID: "ws_a",
		Query:       "composite index on orders created_at",
	})
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	if len(snips) == 0 {
		t.Fatal("expected at least one snippet")
	}
	if snips[0].Text != "composite index on orders created_at" {
		t.Fatalf("nearest=%q", snips[0].Text)
	}

	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "leak ada@example.com in the log",
		Source:      "run_3",
	}); err != nil {
		t.Fatalf("pii ingest err %v (want nil skip)", err)
	}
	var n int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_records WHERE body LIKE '%ada@example.com%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("pii rows=%d want 0", n)
	}
}

func findMigration(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		p := filepath.Join(dir, "db", "migrations", "0008_knowledge_records.sql")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("0008_knowledge_records.sql not found")
	return ""
}
```

The test references `p.pool` — export the field as `pool *pgxpool.Pool` on `PgProvider` (same package, tests can use it). Do not add pool to the `Provider` interface.

- [ ] **Step 2: Confirm fast CI still skips the file, and the tagged test fails to compile/run without `NewPgProvider`**

```bash
go test -race -count=1 ./internal/knowledge/
go test -tags=integration -race -count=1 ./internal/knowledge/ -run PgRetrieve
```

Expected: first command PASS (pg_test.go not compiled). Second command FAIL (`NewPgProvider` undefined) unless Docker is missing, in which case SkipIfProviderIsNotHealthy skips — if that happens, the compile still had to succeed, so write `pg.go` stubs first only after seeing the undefined-symbol failure. If Docker is absent in the worktree, you will see SKIP after `pg.go` exists; that is acceptable. You must still see a compile failure before `pg.go` exists (`NewPgProvider` undefined).

- [ ] **Step 3: Write minimal implementation**

File: `internal/knowledge/pg.go`

```go
package knowledge

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
)

type PgProvider struct {
	pool  *pgxpool.Pool
	embed Embedder
}

func NewPgProvider(ctx context.Context, dsn string, embed Embedder) (*PgProvider, error) {
	if embed == nil {
		embed = HashEmbedder{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PgProvider{pool: pool, embed: embed}, nil
}

func (p *PgProvider) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}

func tokenCount(body string) int {
	n := len([]rune(body)) / 4
	if body != "" && n == 0 {
		n = 1
	}
	return n
}

func (p *PgProvider) Ingest(ctx context.Context, rec Record) error {
	if Blocked(rec.Body) {
		return nil
	}
	conf := rec.Confidence
	if conf == 0 {
		conf = 1
	}
	vec := pgvector.NewVector(p.embed.Embed(rec.Body))
	_, err := p.pool.Exec(ctx, `
INSERT INTO knowledge_records (workspace_id, vault, body, source, embedding, confidence, token_count)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		rec.WorkspaceID, rec.Vault, rec.Body, rec.Source, vec, conf, tokenCount(rec.Body))
	return err
}

func (p *PgProvider) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	budget := q.BudgetTokens
	if budget <= 0 {
		budget = 1200
	}
	vaults := q.Vaults
	if vaults == nil {
		vaults = []string{}
	}
	vec := pgvector.NewVector(p.embed.Embed(q.Query))
	rows, err := p.pool.Query(ctx, `
SELECT body, vault, source, confidence, token_count
FROM knowledge_records
WHERE workspace_id = $1
  AND (cardinality($2::text[]) = 0 OR vault = ANY($2::text[]))
ORDER BY embedding <=> $3
LIMIT 20`, q.WorkspaceID, vaults, vec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Snippet
	sum := 0
	for rows.Next() {
		var s Snippet
		if err := rows.Scan(&s.Text, &s.Vault, &s.Source, &s.Confidence, &s.Tokens); err != nil {
			return nil, err
		}
		if sum+s.Tokens > budget {
			break
		}
		sum += s.Tokens
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PgProvider) Health(ctx context.Context) Health {
	if err := p.pool.Ping(ctx); err != nil {
		return Health{OK: false, LatencyP95Ms: 0}
	}
	return Health{OK: true, LatencyP95Ms: 0}
}

var _ Provider = (*PgProvider)(nil)
```

- [ ] **Step 4: Run tests**

```bash
go test -race -count=1 ./internal/knowledge/
go test -tags=integration -race -count=1 ./internal/knowledge/ -run PgRetrieve
```

Expected: untagged PASS. Tagged PASS if Docker is up; SKIP if not. Do not weaken D9 to run this in fast CI.

- [ ] **Step 5: Commit**

```bash
git add db/migrations/0008_knowledge_records.sql internal/knowledge/pg.go \
  internal/knowledge/pg_test.go go.mod go.sum
git commit -m "feat(knowledge): add pgvector provider and 0008 migration"
```

---

## Task 5: `Enqueuer` + Step 0 on `POST /runs` + T1

**Files:**
- Modify: `internal/queue/scheduler.go` (add interface only)
- Modify: `internal/router/http_router.go` (signature + Retrieve before Enqueue)
- Modify: `cmd/gateway/main.go` (`RegisterRoutes` arity; typed-nil Enqueuer; pass `nil` provider until Task 6)
- Modify: `tests/unit/gateway/http_router_test.go` (`newTestApp` / `newFullApp` extra nil + grounding test)
- Create: `tests/chaos/knowledge_down_test.go`

**Interfaces:**
- Consumes: `knowledge.Provider`, `JoinGrounding`, `RetrieveQuery`
- Produces:
  - `type Enqueuer interface { Enqueue(ctx context.Context, t DispatchTask) (string, error) }`
  - `RegisterRoutes(..., sched queue.Enqueuer, ..., allowlist []string, prov knowledge.Provider)`
  - nil `prov` → `&knowledge.Noop{}` (or `knowledge.Noop{}`)
  - After `ClassifyLane`, before `Enqueue`: Retrieve, join, set `task.Context["grounding"]` iff non-empty; do not overwrite other keys
  - Deadline: slow 400ms, otherwise 150ms
  - Ignore Retrieve error
  - Keep 503 when `sched == nil`

- [ ] **Step 1: Write the failing tests**

Update `tests/unit/gateway/http_router_test.go` `newTestApp` and `newFullApp` **first** so they still compile after the signature change — but write the new tests now; they will fail until the handler copies grounding.

Add to `tests/unit/gateway/http_router_test.go` (keep existing imports; add `knowledge`, `context`, `sync`, and `time` if missing):

```go
type enqueueRecorder struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (r *enqueueRecorder) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks = append(r.tasks, t)
	return t.RunID, nil
}

type groundingStub struct {
	last knowledge.RetrieveQuery
}

func (s *groundingStub) Retrieve(_ context.Context, q knowledge.RetrieveQuery) ([]knowledge.Snippet, error) {
	s.last = q
	return []knowledge.Snippet{{Text: "lesson-one", Vault: "wiki", Source: "t", Confidence: 1, Tokens: 2}}, nil
}
func (s *groundingStub) Ingest(context.Context, knowledge.Record) error { return nil }
func (s *groundingStub) Health(context.Context) knowledge.Health        { return knowledge.Health{OK: true} }

func TestDispatchAttachesGrounding(t *testing.T) {
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	stub := &groundingStub{}
	app := fiber.New()
	router.RegisterRoutes(app, hub, rec, idem, idp, audit.NoopLedger{}, nil, stub)

	tok := testToken(t, idp)
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       "hello",
		"context":      map[string]any{"keep": "me"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d want 202", resp.StatusCode)
	}
	if rec.tasks[0].Context["keep"] != "me" {
		t.Fatalf("lost existing context: %+v", rec.tasks[0].Context)
	}
	if rec.tasks[0].Context["grounding"] != "lesson-one" {
		t.Fatalf("grounding=%v", rec.tasks[0].Context["grounding"])
	}
	if stub.last.WorkspaceID != "ws_x" || stub.last.Query != "hello" {
		t.Fatalf("query %+v", stub.last)
	}
	if stub.last.Deadline != 150*time.Millisecond {
		t.Fatalf("deadline %s want 150ms", stub.last.Deadline)
	}
}
```

Change existing helpers to pass a final `nil` for `prov`:

```go
router.RegisterRoutes(app, hub, nil, idem, idp, audit.NoopLedger{}, nil, nil)
```

File: `tests/chaos/knowledge_down_test.go`

```go
package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

type enqueueRecorder struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (r *enqueueRecorder) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks = append(r.tasks, t)
	return t.RunID, nil
}

type boom struct{}

func (boom) Retrieve(context.Context, knowledge.RetrieveQuery) ([]knowledge.Snippet, error) {
	return nil, errors.New("knowledge down")
}
func (boom) Ingest(context.Context, knowledge.Record) error { return nil }
func (boom) Health(context.Context) knowledge.Health        { return knowledge.Health{} }

func TestKnowledgeDownStillAccepted(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_test",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := &enqueueRecorder{}
	app := fiber.New()
	router.RegisterRoutes(app, stream.NewHub(), rec, idempotency.NewInMemoryStore(24*time.Hour), idp, audit.NoopLedger{}, nil, boom{})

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
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d want 202 body %s", resp.StatusCode, raw)
	}
	if len(rec.tasks) != 1 {
		t.Fatalf("enqueued %d", len(rec.tasks))
	}
	if _, ok := rec.tasks[0].Context["grounding"]; ok {
		t.Fatalf("grounding present on failure: %+v", rec.tasks[0].Context)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
go test -race -count=1 ./tests/unit/gateway/ -run 'DispatchAttachesGrounding|DispatchRunsEnqueued|Healthz'
go test -race -count=1 ./tests/chaos/ -run KnowledgeDown
```

Expected: compile error (wrong `RegisterRoutes` arity) or FAIL (202 not returned / grounding missing).

- [ ] **Step 3: Write minimal implementation**

In `internal/queue/scheduler.go`, add next to `Scheduler`:

```go
type Enqueuer interface {
	Enqueue(ctx context.Context, t DispatchTask) (string, error)
}
```

`*Scheduler` already has that method — do not change `Enqueue`.

In `internal/router/http_router.go`:

1. Import `"time"` is already there; add `"github.com/aegis/aegis/internal/knowledge"`.
2. Change the signature to `sched queue.Enqueuer` and add `prov knowledge.Provider` as the last parameter.
3. At the top of the function: `if prov == nil { prov = knowledge.Noop{} }`.
4. After `lane := ClassifyLane(...)` and after the `DispatchTask{...}` literal is built, **before** the `sched == nil` check:

```go
		dl := 150 * time.Millisecond
		if lane == LaneSlow {
			dl = 400 * time.Millisecond
		}
		snippets, _ := prov.Retrieve(c.Context(), knowledge.RetrieveQuery{
			WorkspaceID: body.WorkspaceID,
			Query:       body.Prompt,
			Deadline:    dl,
		})
		if g := knowledge.JoinGrounding(snippets); g != "" {
			if task.Context == nil {
				task.Context = map[string]any{}
			}
			task.Context["grounding"] = g
		}
```

Do not change status codes, idempotency, or middleware order.

In `cmd/gateway/main.go` replace the `RegisterRoutes` call with:

```go
		var enq queue.Enqueuer
		if sched != nil {
			enq = sched
		}
		router.RegisterRoutes(app, hub, enq, idem, idp, ledger, nil, nil)
```

This avoids the typed-nil interface bug. Provider stays `nil` (Noop) until Task 6. Add the `queue` import only if not already implied via existing `queue.New` — `queue` is already imported.

Grep for remaining callers and fix them:

```bash
rg "RegisterRoutes\(" --glob '*.go'
```

Only `cmd/gateway/main.go` and `tests/unit/gateway/http_router_test.go` should call it. `mcp_server_test.go` references the symbol without calling.

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test -race -count=1 ./internal/queue/ ./internal/router/ ./internal/knowledge/ ./tests/unit/gateway/ ./tests/chaos/ ./cmd/gateway/
```

Expected: PASS. `TestDispatchRunsEnqueued` still 503 (nil scheduler). `TestDispatchAttachesGrounding` 202. T1 202 + enqueue + no grounding key.

- [ ] **Step 5: Commit**

```bash
git add internal/queue/scheduler.go internal/router/http_router.go cmd/gateway/main.go \
  tests/unit/gateway/http_router_test.go tests/chaos/knowledge_down_test.go
git commit -m "feat(knowledge): fail-open Step 0 grounding on POST /runs"
```

---

## Task 6: `NewFromEnv` + Gateway construct

**Files:**
- Create: `internal/knowledge/construct.go`
- Test: `internal/knowledge/construct_test.go`
- Modify: `cmd/gateway/main.go` (`NewApp` calls `knowledge.NewFromEnv()`)

**Interfaces:**
- Consumes: `NewGuarded`, `NewPgProvider`, `Noop`, `HashEmbedder`
- Produces: `func NewFromEnv() Provider`
  1. Inner = `Noop{}`
  2. If `AEGIS_PG_DSN` non-empty, try `NewPgProvider` with a short timeout; on error log and keep Noop
  3. Return `NewGuarded(inner, nil)`
  4. **Do not** read `AEGIS_KNOWLEDGE`

- [ ] **Step 1: Write the failing tests**

File: `internal/knowledge/construct_test.go`

```go
package knowledge

import (
	"context"
	"testing"
)

func TestNewFromEnvNoDSNIsGuardedNoop(t *testing.T) {
	t.Setenv("AEGIS_PG_DSN", "")
	p := NewFromEnv()
	got, err := p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	t.Setenv("AEGIS_KNOWLEDGE", "off")
	got, err = p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("off: got=%v err=%v", got, err)
	}
}

func TestNewFromEnvBadDSNFallsBack(t *testing.T) {
	t.Setenv("AEGIS_PG_DSN", "not-a-dsn")
	p := NewFromEnv()
	if p == nil {
		t.Fatal("nil provider")
	}
	got, err := p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

```bash
go test -race -count=1 ./internal/knowledge/ -run NewFromEnv
```

Expected: FAIL (`NewFromEnv` undefined).

- [ ] **Step 3: Write minimal implementation**

File: `internal/knowledge/construct.go`

```go
package knowledge

import (
	"context"
	"log"
	"os"
	"time"
)

func NewFromEnv() Provider {
	var inner Provider = Noop{}
	if dsn := os.Getenv("AEGIS_PG_DSN"); dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		p, err := NewPgProvider(ctx, dsn, HashEmbedder{})
		cancel()
		if err != nil {
			log.Printf("aegis-knowledge: pg init failed: %v (using Noop)", err)
		} else {
			inner = p
		}
	}
	return NewGuarded(inner, nil)
}
```

In `cmd/gateway/main.go` `NewApp`, import `knowledge` and replace the Task 5 `nil` provider argument:

```go
		prov := knowledge.NewFromEnv()
		router.RegisterRoutes(app, hub, enq, idem, idp, ledger, nil, prov)
```

Do not read `AEGIS_KNOWLEDGE` in `NewApp` or `NewFromEnv`. Do not add `PgDSN` to `internal/config` unless a later task needs it — this slice reads the env in `NewFromEnv` only.

- [ ] **Step 4: Run tests to verify they pass**

```bash
go test -race -count=1 ./internal/knowledge/ ./internal/router/ ./tests/unit/gateway/ ./tests/chaos/ ./cmd/gateway/
go test -race -count=1 ./...
```

Expected: PASS. `./...` may skip integration-tagged files. Do not fail the task on unrelated pre-existing F4/capability untracked files; only staged F10 files must compile.

If `./...` fails because of **untracked** capability files that Go still picks up (`internal/router/capability.go`), move them out of the way for the verification run or leave them untracked and do not `git add` them. Do not "finish" F4 in this branch.

- [ ] **Step 5: Commit**

```bash
git add internal/knowledge/construct.go internal/knowledge/construct_test.go cmd/gateway/main.go
git commit -m "feat(knowledge): construct Guarded(Noop|Pg) from AEGIS_PG_DSN"
```

---

## Spec coverage (self-review)

| Spec item | Task |
|---|---|
| D1 Provider Retrieve/Ingest/Health | 1 |
| D1 Noop default | 1, 6 |
| D1 Guarded wrap | 2, 6 |
| D1 `Context["grounding"]` | 5 |
| D1 PgProvider + HashEmbedder | 3, 4 |
| D1 PII on Ingest | 3, 4 |
| D1 T1 202 + enqueue | 5 |
| D3 no Ingest on dispatch | 5 (Retrieve only) |
| D4 env re-read, construct ignores flag | 2, 6 |
| D5 150/400ms from lane | 2 (enforcement), 5 (mapping) |
| D6 circuit 5 / 60s, fake clock | 2 |
| D7 HashEmbedder algorithm | 3 |
| D8 file isolation / 0008 | 4, Global Constraints |
| D9 integration build tag | 4 |
| D10 Enqueuer + typed-nil | 5 |
| JoinGrounding no XML | 1, 5 |
| `NewFromEnv` PG fail → Noop | 6 |
| Auto-compound / decay / F7 inject | **out of scope** |

Placeholder scan: no TBD/TODO in task steps. Types (`RetrieveQuery`, `Enqueuer`, `NewGuarded(inner, now)`, `NewFromEnv() Provider`) are named the same in every task that uses them.
