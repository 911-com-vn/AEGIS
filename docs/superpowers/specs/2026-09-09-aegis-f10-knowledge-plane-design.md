# AEGIS Phase F10 — Knowledge Plane Design Supplement

**Date:** 2026-09-09
**Phase:** F10 (Knowledge Plane, 3 weeks L1+L2)
**Status:** Approved (brainstorming session 2026-09-09)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §18 (auto-compounding), §19 (redactor + decay)
**Main spec:** [`AEGIS_IMPLEMENTATION_SPEC.md`](2026-09-06-aegis-implementation-spec.md) §F10

---

> **Update 2026-12-29:** D2 (`Decay`) and D3 (`ShouldAutoCompound`) were removed; see [the learning stores](2026-12-29-aegis-learning-stores.md).

## Purpose

This document supplements the main spec §F10 with the F10-specific
decisions made during brainstorming. The main spec is the
architectural source of truth; this supplement records what was
locked in.

## Locked Decisions

### D1. Most of F10 is already shipped

Most F10 deliverables already exist on `main`:
`internal/knowledge/{provider,noop,pg,redactor,guard,embed,join,construct}.go`
plus matching tests; `tests/chaos/knowledge_down_test.go` (T1).

F10 ships the **remaining gaps**:
- `migrations/0004_knowledge_records.sql` (pgvector schema)
- `internal/knowledge/decay.go` (arch §19.3 formula)
- `internal/knowledge/symbolic.go` (Mermaid enable gate, arch §18.2)
- 2 integration tests (`redaction_pii_test.go`, `auto_compound_test.go`)

### D2. Decay formula (arch §19.3, spec §F10.4)

```
confidence *= exp(-λ * days_since_observed) * exp(-μ * commits_since)
```

Default `λ = 0.005`, `μ = 0.05`. Implementation is a pure function
`Decay(confidence, days, commits) float64` with bounds-checking:
negative inputs return the input unchanged (decay is one-directional).

### D3. Auto-compounding 3 conditions (arch §18.1)

`ShouldAutoCompound(fact Fact) bool` returns true iff:
- (a) ≥ 3 distinct workspaces hit the same fact (`fact.WorkspaceHits ≥ 3`)
- (b) confidence ≥ 0.8 (`fact.Confidence ≥ 0.8`)
- (c) age ≤ 7 days (`fact.AgeDays ≤ 7`)

Compound iff a ∧ b ∧ c. Pure function over the `Fact` struct
(defined inline; pending migration to the F10 records table).

### D4. Symbolic-memory enable gate (arch §18.2)

`EnableSymbolicCompression(logType string) bool` reads from the F11
metric registry. Dev mode: in-process map; production: Prometheus
query. Threshold: `aegis.symbolic.compression_ratio > 1.5` over a 24h
pilot window per log type.

### D5. PII redactor full coverage (arch §19.1)

The existing `redactor.go` covers most cases. The new integration
test exercises the full list:

- Email addresses (`user@example.com`)
- IPv4 / IPv6 addresses
- US Social Security Numbers (NNN-NN-NNNN)
- AWS access keys (`AKIA[A-Z0-9]{16}`)
- GitHub personal tokens (`ghp_` + 36 alphanumeric)
- JWTs (`eyJ.eyJ.signature`)
- Bearer auth headers (`Bearer <token>`)
- Basic auth credentials

Each case verifies the pattern is replaced with `***` in the redacted
output.

### D6. pgvector schema (spec §F10.3)

```sql
-- migrations/0004_knowledge_records.sql
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS knowledge_records (
  id            BIGSERIAL PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  fact          TEXT NOT NULL,
  embedding     vector(1536),
  confidence    REAL NOT NULL DEFAULT 0.5,
  source_type   TEXT NOT NULL,
  source_id     TEXT NOT NULL,
  observed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (source_type, source_id, fact)
);
CREATE INDEX IF NOT EXISTS knowledge_records_workspace_idx
  ON knowledge_records (workspace_id, observed_at DESC);
CREATE INDEX IF NOT EXISTS knowledge_records_embedding_hnsw_idx
  ON knowledge_records USING hnsw (embedding vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);
```

Up-only; the SQL file is committed for ops to apply via
`migrations/run.sh`.

### D7. Test environment ergonomics

Two of the integration tests need a Postgres+pgvector instance. CI
runs them via:

```bash
AEGIS_TEST_PG="postgres://postgres@localhost:15432/aegis_test?sslmode=disable" \
  go test ./tests/integration/
```

If `AEGIS_TEST_PG` is unset, the tests skip (matching the F6/F7/F8
pattern).

## F10 Task Decomposition (final)

1. **Pre-flight** — verify F0-F11 green.
2. `migrations/0004_knowledge_records.sql` + integration test.
3. `internal/knowledge/decay.go` + unit tests (4 tests per §F10.4).
4. `internal/knowledge/symbolic.go` + unit tests (3 tests for
   compression-ratio threshold) + auto_compound integration test.
5. `tests/integration/redaction_pii_test.go` (full arch §19.1 PII
   list — 8 cases) + tag `v0.1.0-f10-knowledge-plane`.

## Open Items

None — all decisions captured above.

## Relationship to Main Spec

This supplement does NOT modify the main spec. Where the main spec and
this supplement disagree, the main spec wins. The supplement exists to
record F10-specific scoping decisions, not to amend the master spec.

## Cross-References

- Arch doc: §18 (auto-compounding), §19 (redactor + decay)
- Main spec: §F10 (acceptance criteria, deliverables)
- F2 deliverables: NATS subject conventions for knowledge-plane events
- F8 deliverables: `internal/knowledge/join.go` returns the joined
  grounding block used in Profile B Step 0
- F11 deliverables: metric registry (used by symbolic.go)
- Existing files on main: `provider.go`, `noop.go`, `pg.go`,
  `redactor.go`, `guard.go`, `embed.go`, `join.go`, `construct.go`

---

*End of F10 supplement. Hand off to writing-plans skill.*
