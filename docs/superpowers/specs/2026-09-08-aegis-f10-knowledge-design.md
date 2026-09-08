# AEGIS Phase F10 — Knowledge Plane Design Supplement

**Date:** 2026-09-08
**Phase:** F10 (MemoryProvider + Step 0 grounding, option B slice)
**Status:** Draft for review (brainstorming session 2026-09-08)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §16, §17, §19.1
**Main spec:** [`2026-09-06-aegis-implementation-spec.md`](2026-09-06-aegis-implementation-spec.md) §F10

---

## Purpose

This document supplements the main spec §F10 with decisions locked in
brainstorming. Architecture §16–§17 is the source of truth for the
`MemoryProvider` contract, four vaults, and Step 0 fail-open discipline.
This slice lands a **pluggable Knowledge Plane** that is off the critical
path (N2, N3, T1) without waiting for F4 Profile A, F5 approval, or F8
SDLC.

---

## Locked Decisions

### D1. Slice = option B (core + real pgvector + mock embeddings)

Not the full 3-week F10 demo (95% of Profile A queries < 150ms). This slice:

- Implements `Provider` (Retrieve / Ingest / Health)
- Defaults to **Noop**
- Wraps every provider with Guarded: kill switch, deadline, circuit breaker,
  panic recover — Retrieve never throws to the HTTP handler
- Wires **one** call site: `POST /api/v1/runs` copies a grounding string into
  `DispatchTask.Context["grounding"]` (may be absent/empty)
- Implements `PgProvider` against PostgreSQL + pgvector
- Embeds with `HashEmbedder` (deterministic 1536-d floats, no network)
- Redacts PII on **Ingest** only
- Proves T1: provider error/timeout → dispatch still `202` + enqueue

Does **not**: auto-compound (arch §18.1), decay (arch §19.3), Redis retrieve
cache, four-vault product logic, NATS TurnEvent ingest, Skill Library
matching, Code-Graph, symbolic memory, F7 interceptor injection of the
dossier (Context map only this slice).

### D2. Approach = Guarded decorator + Gateway Step 0 fail-open

Rejected: library-only (T1 would be vacuous) and four-vault + NATS ingest
(overlaps F4/F8).

### D3. Dispatch does not Ingest

`POST /runs` only **Retrieve**s. Ingest is tested directly against
Noop/PgProvider. Cold-path enqueue from TurnEvents is F+.

Arch §16.1 `ingest(turn: TurnEvent)` is **not** implemented this slice.
Go `Ingest` takes a `Record` (workspace + vault + body + source). That is
a deliberate slice-local narrowing, not a replacement of the arch contract.

### D4. Kill switch

`AEGIS_KNOWLEDGE=off` (case-insensitive, trimmed) → Guarded skips inner
Retrieve, returns `[]Snippet, nil`. Re-read from the environment **on every
Retrieve** so tests can flip it without process restart. Unset or any other
value → inner provider runs. Nil inner pointer → treat as Noop.

Construction **must not** consult this flag. If it did, flipping the env
without restart could not re-enable a Pg inner that was never built.

### D5. Deadlines

| Lane | Deadline |
|---|---|
| `fast`, `ops`, empty/unknown | 150ms |
| `slow` | 400ms |

Taken from `ClassifyLane` result already computed in the handler
(`internal/router/lane_classifier.go`: `LaneFast` / `LaneOps` / `LaneSlow`).

### D6. Circuit breaker

Five consecutive Retrieve failures (timeout, error, or panic) → open 60s.
While open, Retrieve returns `[]` without calling inner. A success in
half-open (first call after 60s) closes the circuit. Failures while open
do not extend the window (fixed 60s from the trip). Inject a
`func() time.Time` clock (default `time.Now`) for tests.

Circuit applies to **Retrieve only**. Ingest and Health always call inner.

### D7. Embedder

```go
type Embedder interface {
    Embed(text string) []float32 // length 1536
}
```

`HashEmbedder`: no HTTP. Algorithm:

1. For `i = 0, 1, …` compute `SHA-256(utf8(text) || uint32le(i))` until
   at least `1536 * 4 = 6144` bytes.
2. Interpret the first 6144 bytes as 1536 little-endian `float32`.
3. L2-normalize. If the Euclidean norm is 0, return `[1, 0, 0, …]` so
   callers never see NaN.

Same input → same vector. Different inputs are not required to be far
apart; tests only assert determinism and that two distinct strings differ
in at least one component.

Cloud `text-embedding-3-small` is F+ (workspace `hybrid`/`cloud` modes).

### D8. Isolation

Work on branch `feat/f10-knowledge` (worktree at execution). Touch:

- `internal/knowledge/*`
- `db/migrations/0008_knowledge_records.sql`
- `internal/queue/scheduler.go` (add `Enqueuer` interface only)
- `internal/router/http_router.go` (Retrieve + Context + Enqueuer param)
- `cmd/gateway/main.go` (`NewApp` constructs the provider)
- `internal/config/config.go` only if `AEGIS_PG_DSN` is added to `Config`
- `tests/unit/gateway/http_router_test.go` (new `RegisterRoutes` arity)
- `tests/chaos/knowledge_down_test.go`
- this spec + later plan

Do not stage unrelated F3/F6/capability WIP, `docs/architecture/`,
`node-daemon/node_modules/`, or the stray
`docs/superpowers/specs/2026-09-07-aegis-f7-interceptors.md`.

### D9. Pg tests vs CI

Fast CI is `go test -race -count=1 ./...` with **no** `-short` and **with**
Docker on `ubuntu-latest`. A Docker-availability skip would therefore
**run** pgvector tests on every PR.

`pg_test.go` therefore uses `//go:build integration` — the same gate as
`tests/integration/migration_test.go`. Fast CI never compiles it. When
someone runs `-tags=integration`, additionally skip if Docker is
unavailable.

T1, Guard, Redactor, and HashEmbedder tests have **no** build tag and
always run.

### D10. `Enqueuer` interface for T1

`RegisterRoutes` currently takes `*queue.Scheduler`. Nil scheduler → 503,
so T1 cannot prove enqueue without Redis unless the parameter is an
interface.

Add in `internal/queue/scheduler.go`:

```go
type Enqueuer interface {
    Enqueue(ctx context.Context, t DispatchTask) (string, error)
}
```

`*Scheduler` already has that method. `RegisterRoutes` takes `queue.Enqueuer`
instead of `*queue.Scheduler`. Chaos T1 passes an in-memory recorder.
No Redis in T1. Do not otherwise refactor the scheduler.

---

## Filename deviations from main spec §F10.3

The main spec names are superseded for this slice:

| Main spec §F10.3 | This slice | Why |
|---|---|---|
| `noop_provider.go` | `noop.go` | shorter; package is already `knowledge` |
| `pg_provider.go` | `pg.go` | same |
| `grounding.go` | `guard.go` + `join.go` | Guarded decorator is the Step 0 discipline; join is a pure helper |
| `migrations/0004_knowledge_records.sql` | `db/migrations/0008_knowledge_records.sql` | 0005–0007 already shipped |
| `tests/integration/redaction_pii_test.go` | `internal/knowledge/redactor_test.go` (+ pg PII skip under integration tag) | unit is enough this slice |
| `tests/integration/auto_compound_test.go` | **not written** | auto-compound deferred (D1) |

---

## Go types

```go
type RetrieveQuery struct {
    WorkspaceID  string
    Query        string
    FilesInScope []string // ignored this slice (no SQL filter)
    Vaults       []string // empty → all vaults in the workspace
    BudgetTokens int      // 0 → 1200
    Deadline     time.Duration // filled by Guarded from lane if zero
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
    Vault       string // chat|skill|wiki|codegraph
    Body        string
    Source      string
    Confidence  float64 // 0 → 1.0 on ingest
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

`Retrieve` implementations (including Guarded) return `[]Snippet, nil` on
timeout, cancel, inner error, circuit open, or panic. The `error` return is
reserved for programming mistakes (nil receiver on a non-Guarded type).
HTTP code **must ignore the error** and treat the slice as the dossier.

`JoinGrounding(snippets []Snippet) string` joins `Snippet.Text` with
`"\n---\n"`. Returns `""` for empty input. **No** `<aegis-context>` wrapper
— F7 `appendContext` adds tags later. Putting the wrapper here would
double-wrap when F7 is wired.

Omit `Context["grounding"]` when the joined string is empty.

---

## Files

| Path | Role |
|---|---|
| `internal/knowledge/provider.go` | Types + interface |
| `internal/knowledge/noop.go` | Default provider |
| `internal/knowledge/guard.go` | Kill switch, deadline, circuit, recover |
| `internal/knowledge/join.go` | `JoinGrounding` |
| `internal/knowledge/redactor.go` | PII denylist on Ingest |
| `internal/knowledge/embed.go` | Embedder + HashEmbedder |
| `internal/knowledge/pg.go` | PgProvider (pgx pool + pgvector-go) |
| `internal/knowledge/construct.go` | `NewFromEnv` → Guarded(Noop\|Pg) |
| `db/migrations/0008_knowledge_records.sql` | Schema |
| `internal/queue/scheduler.go` | `Enqueuer` interface |
| `internal/router/http_router.go` | Step 0 call before Enqueue |
| `cmd/gateway/main.go` | `NewApp` calls `knowledge.NewFromEnv` |
| `tests/chaos/knowledge_down_test.go` | T1 |

---

## Schema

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

Column `body` not `text` (SQL keyword). No FKs to audit/principals this slice.
No `pg_trgm` this slice (arch §16.3 lists it; full-text is F+).

Pg Retrieve:

1. Embed `q.Query` with the injected `Embedder`.
2. `SELECT body, vault, source, confidence, token_count FROM knowledge_records
   WHERE workspace_id = $1
     AND (cardinality($vaults) = 0 OR vault = ANY($vaults))
   ORDER BY embedding <=> $q
   LIMIT 20`
3. Walk rows in that order; append while `SUM(token_count) <= BudgetTokens`
   (default 1200). Stop at the first row that would exceed the budget
   (do not take a partial body).

Token count on ingest = `len([]rune(body))/4` (integer division, min 1 if
body is non-empty). Cheap heuristic, not a tokenizer.

`FilesInScope` is accepted on the query struct and ignored.

Use `github.com/pgvector/pgvector-go` for the `vector` column. Add
`github.com/testcontainers/testcontainers-go` and
`github.com/testcontainers/testcontainers-go/modules/postgres` only in
the integration-tagged test file (module still lands in `go.mod`).

---

## Guarded / Noop / Health

`NewGuarded(inner Provider, now func() time.Time) *Guarded` — `now == nil`
→ `time.Now`. Nil inner → `&Noop{}`.

| Method | Guarded behavior |
|---|---|
| Retrieve | kill switch / circuit / deadline context / recover → `[] , nil` |
| Ingest | pass-through; recover panic → `error` (do not crash the process) |
| Health | if kill switch off → `{OK: true, LatencyP95Ms: 0}` without calling inner; else inner.Health (circuit does not apply) |

Noop:

- Retrieve → `nil, nil` (len 0)
- Ingest → `nil` (drop)
- Health → `{OK: true, LatencyP95Ms: 0}`

Pg Health: `SELECT 1` ping. `OK` is ping success. `LatencyP95Ms` is `0`
this slice (no histogram). Connect failure at `NewFromEnv` logs and
falls back to Noop — Gateway still starts (N2).

---

## Gateway wiring

`RegisterRoutes` signature becomes:

```go
func RegisterRoutes(
    app *fiber.App,
    hub *stream.Hub,
    sched queue.Enqueuer,
    idem *idempotency.InMemoryStore,
    idp auth.IdentityProvider,
    ledger audit.Ledger,
    allowlist []string,
    prov knowledge.Provider,
)
```

Nil `prov` → `&knowledge.Noop{}`. Callers to update in the same task:

- `cmd/gateway/main.go` (`NewApp`)
- `tests/unit/gateway/http_router_test.go` (`newTestApp`, `newFullApp`)

`mcp_server_test.go` only references the symbol; no arity change there.

After `ClassifyLane`, **before** `Enqueue`:

1. Deadline from lane (D5). `WorkspaceID` and `Query` from the request
   body (`body.WorkspaceID`, `body.Prompt`) — same fields the handler
   already copies onto `DispatchTask`. Token-derived tenant (arch §20.1)
   is **out of slice**; do not invent it.
2. `snippets, _ := prov.Retrieve(c.Context(), q)` — ignore error.
3. `grounding := knowledge.JoinGrounding(snippets)`
4. If `grounding != ""`, set `task.Context` (create map if nil)
   `["grounding"]` to that string. Do not overwrite other keys.

Do not change status codes, idempotency, or auth middleware. Retrieve
happens even when later enqueue fails — that is acceptable this slice
(retrieve is read-only). If `sched == nil`, keep today's 503; T1 does
not use a nil scheduler.

`knowledge.NewFromEnv()` (called from `NewApp`, not from `cmd/gatewayd`):

1. Inner = `&Noop{}`.
2. If `AEGIS_PG_DSN` is non-empty, try `NewPgProvider`; on error log and
   keep Noop.
3. Return `NewGuarded(inner, nil)`.
4. Do **not** read `AEGIS_KNOWLEDGE` here (D4).

---

## Redactor (Ingest only)

Block (skip ingest, return nil) if `body` matches any of these,
case-insensitive:

- Email-like: `\b[^@\s]+@[^@\s]+\.[^@\s]+\b`
- Card-like: `\b(?:\d[ -]*?){13,19}\b`
- Secret-shape: `\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`
  (hyphen **or** underscore so `ghp_` GitHub PATs match; arch §19.1)

Clean sentences ingest. Retrieve does not re-redact (write-path only,
arch §19.1).

This is a **subset** of arch §19.1. Deferred this slice: connection
URIs, `PGPASSWORD=` / `*_API_KEY` env assignments, JWT `eyJ…`,
`Authorization:` headers, key filenames, Vietnamese CCCD/phone/payroll.
A later F+ expands the denylist; do not silently drop the rest of the
table into this slice.

Pg Ingest that the redactor rejects inserts **0** rows (tested under the
integration tag).

---

## Tests

| File | Always in CI | Asserts |
|---|---|---|
| `internal/knowledge/guard_test.go` | yes | off; deadline; 5 failures → open 60s; panic → `[]` |
| `internal/knowledge/redactor_test.go` | yes | email, card, `sk-` and `ghp_` blocked; clean allowed |
| `internal/knowledge/embed_test.go` | yes | stable hash; different inputs differ; len 1536; no NaN |
| `internal/knowledge/join_test.go` | yes | empty → `""`; two snippets joined by `\n---\n`; no XML wrapper |
| `internal/knowledge/pg_test.go` | **no** (`//go:build integration`) | ingest 2 → retrieve nearest; PII ingest inserts 0 rows |
| `tests/chaos/knowledge_down_test.go` | yes | T1: erroring provider, `POST /api/v1/runs` → 202, enqueue called |

T1 shape: Fiber app + `enqueueRecorder` (implements `queue.Enqueuer`) +
a `Provider` whose Retrieve returns an error (or panics). Handler still
`202` and recorder sees one `Enqueue` whose `Context` has no
`grounding` key. Auth: reuse the mock provider + bearer pattern from
`http_router_test.go` if the route is behind auth in the test harness;
if existing `/runs` tests post without a token and still hit the
handler, match that.

Existing `newTestApp` passes `sched=nil` and will need one extra `nil`
for `prov` (treated as Noop). That must not change `/healthz` or
`/runs` status codes when knowledge is a Noop.

---

## Error table

| Case | Retrieve | Ingest | HTTP `/runs` |
|---|---|---|---|
| Knowledge off | `[]` | n/a (Retrieve only) | 202 |
| Deadline / cancel | `[]` | n/a | 202 |
| PG down (Retrieve) | `[]` | n/a | 202 |
| PG down (Ingest) | n/a | error to caller | n/a (ingest not on path) |
| Circuit open | `[]` (no inner call) | inner still used | 202 |
| Inner panic | `[]` | error | 202 |
| PII | n/a | skip, nil | n/a |
| `NewFromEnv` PG connect fail | Noop inner | Noop drop | 202 |

---

## Acceptance vs spec §F10.2

| Criterion | This slice |
|---|---|
| T1 kill knowledge → tests still pass | `knowledge_down_test.go` + Guarded |
| Deadline 150/400ms | Guarded + lane |
| Circuit 5 / 60s | Guarded + fake clock |
| `AEGIS_KNOWLEDGE=off` no restart | env re-read per Retrieve |
| Auto-compound 3 conditions | **Deferred** |
| Redactor PII on write | Ingest redactor tests + pg PII skip |

---

## Task sketch (expanded in the implementation plan)

1. Types + Noop + `JoinGrounding` + unit tests
2. Guarded (kill switch, deadline, circuit, recover)
3. Redactor + HashEmbedder
4. Migration + PgProvider + integration-tagged testcontainers tests
5. `Enqueuer` interface + wire `RegisterRoutes` + T1 chaos test
6. `NewFromEnv` + `NewApp` construct Guarded(Noop\|Pg)

---

## Spec self-review

- No TBD in requirements. D9 uses the integration build tag because fast
  CI has Docker and does not pass `-short`.
- D1 vs full F10 demo: narrower; Profile A latency campaign is F4+.
- Retrieve `error` is documented as unused by HTTP (fail-open).
- Ingest not on dispatch path (D3) so PG errors cannot 500 `/runs`.
- Column name `body` avoids SQL `text` clash.
- Next migration number **0008** (0005–0007 already used).
- Kill switch is Guarded-only (D4); construction uses DSN only.
- `Enqueuer` (D10) is the minimum change that makes T1 Redis-free.
- `Context["grounding"]` is raw joined text so F7 will not double-wrap.
- Redactor is an explicit subset of arch §19.1; `ghp_` matches GitHub PATs.
- Arch `ingest(TurnEvent)` vs slice `Ingest(Record)` is called out in D3.
- `FilesInScope` is accepted and ignored so the Go type can grow later
  without a signature change.
