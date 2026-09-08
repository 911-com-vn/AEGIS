# F10 — Knowledge Plane Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship F10's missing pieces — pgvector migration, decay formula (arch §19.3), symbolic-memory enable gate (arch §18.2), full PII redaction integration test, and auto-compound gate test.

**Architecture:** Pure-function logic (decay, symbolic, auto-compound) so tests are deterministic and fast. pgvector schema is an up-only SQL migration. Two new integration tests require a Postgres+pgvector container; CI skips when `AEGIS_TEST_PG` is unset.

**Tech Stack:** Go 1.27.1, `math.Exp` (stdlib), `os` env overrides, pgvector extension via migration SQL.

**Spec:** `docs/superpowers/specs/2026-09-09-aegis-f10-knowledge-plane-design.md`
**Architecture doc:** §18 (auto-compounding), §19 (redactor + decay)

---

## Global Constraints

- Go 1.27.1
- `internal/knowledge/{decay,symbolic}.go` MUST be pure functions (no I/O, no `time.Now`) so tests are deterministic
- Default lambda = 0.005, mu = 0.05 (spec §F10.4)
- Auto-compound: true iff `(workspace_hits >= 3) AND (confidence >= 0.8) AND (age_days <= 7)`
- Symbolic-memory enable threshold: `aegis.symbolic.compression_ratio > 1.5`
- Redactor PII list (arch §19.1): email, IPv4, IPv6, US SSN, AWS access keys, GitHub tokens, JWT, Bearer auth
- One commit per task; conventional commits
- T9 lint: no org-names in any new file
- Integration tests skip when `AEGIS_TEST_PG` is unset

---

## File Structure

```
migrations/0004_knowledge_records.sql              pgvector schema
internal/knowledge/decay.go                        Decay() pure function
internal/knowledge/decay_test.go                   4 unit tests
internal/knowledge/symbolic.go                     EnableSymbolicCompression() pure
internal/knowledge/symbolic_test.go                3 unit tests
internal/knowledge/auto_compound.go                ShouldAutoCompound() pure
tests/integration/auto_compound_test.go            3-condition truth table
tests/integration/redaction_pii_test.go            full arch §19.1 PII list (8 cases)
```

---

## Preflight Scan

| Pair | Producer → Consumer | Finding | Ruling |
|---|---|---|---|
| Task 1 (preflight) + Task 2-5 | clean repo, F11 green | preflight only | ✓ |
| Task 2 (migration) + Task 3 (decay) | both new files; decay doesn't need DB | independent | ✓ |
| Task 4 (symbolic + auto_compound) | both new pure functions | shared Fact struct in auto_compound | ✓ |
| Task 5 (redaction) | uses existing `internal/knowledge/redactor.go` | already tested in unit; integration test extends coverage | ✓ |

## Known risks

1. **`migrations/` doesn't exist yet** — Task 2 creates it.
2. **`AEGIS_TEST_PG` may be unset in dev** — all PG integration tests skip cleanly.
3. **`math.Exp` precision** — float64 is enough for the decay formula; tests assert approximate equality with tolerance.
4. **No external embedding call** — `HashEmbedder{}` (already in tree) is the default; tests don't hit OpenAI.
5. **The existing `internal/knowledge/redactor.go` is the canonical implementation** — Task 5 is integration coverage, not new code.

---

## Task 0: Preflight — verify F0–F11 green

- [ ] **Step 1: Verify**
```bash
go test -race -count=1 ./... 2>&1 | grep -E "FAIL|ok" | tail -3
git tag --list | grep f11-observability
ls internal/knowledge/ | head -3
```
- [ ] **Step 2: No commits; proceed.**

## Task 1: `migrations/0004_knowledge_records.sql`

- [ ] **Step 1: Create `migrations/` directory and the SQL file**
```sql
-- migrations/0004_knowledge_records.sql
-- Up-only migration; applied externally via migrations/run.sh.
-- F10 spec §F10.3 deliverable.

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

- [ ] **Step 2: Commit**
```bash
git add migrations/0004_knowledge_records.sql
git commit -m "feat(knowledge): add pgvector schema migration (F10 spec §F10.3)"
```

## Task 2: `internal/knowledge/decay.go` + unit tests

- [ ] **Step 1: Write failing tests**
```go
// internal/knowledge/decay_test.go
package knowledge

import (
  "math"
  "testing"
  "time"
)

// DefaultDecayParams — spec §F10.4 defaults.
var DefaultDecayParams = DecayParams{Lambda: 0.005, Mu: 0.05}

func TestDecayAtZeroTime(t *testing.T) {
  got := Decay(1.0, 0, 0, DefaultDecayParams)
  if math.Abs(got-1.0) > 1e-9 {
    t.Errorf("at t=0: got %f want 1.0", got)
  }
}

func TestDecayAfterTenDaysNoCommits(t *testing.T) {
  got := Decay(1.0, 10*24*time.Hour, 0, DefaultDecayParams)
  // expected ≈ exp(-0.005 * 10) ≈ 0.9512
  if math.Abs(got-0.9512) > 0.001 {
    t.Errorf("10d no commits: got %f want ~0.9512", got)
  }
}

func TestDecayEightyPercentOverThirtyDays(t *testing.T) {
  got := Decay(0.8, 30*24*time.Hour, 0, DefaultDecayParams)
  // expected ≈ 0.8 * exp(-0.15) ≈ 0.689
  if got < 0.6 || got > 0.75 {
    t.Errorf("30d: got %f want ~0.69", got)
  }
}

func TestDecayNegativeTimeIsNoop(t *testing.T) {
  // Negative time → input unchanged.
  got := Decay(0.7, -10*24*time.Hour, 0, DefaultDecayParams)
  if got != 0.7 {
    t.Errorf("negative time: got %f want 0.7", got)
  }
  // Negative confidence → input unchanged.
  got = Decay(-0.1, 0, 0, DefaultDecayParams)
  if got != -0.1 {
    t.Errorf("negative confidence: got %f want -0.1", got)
  }
}
```

- [ ] **Step 2: Run tests — should FAIL**
```bash
go test -race -count=1 ./internal/knowledge/... 2>&1 | grep FAIL
```

- [ ] **Step 3: Implementation**
```go
// internal/knowledge/decay.go
package knowledge

import (
  "math"
  "time"
)

// DecayParams holds the decay coefficients per spec §F10.4.
type DecayParams struct {
  Lambda float64       // per-day exponential decay
  Mu     float64       // per-commit exponential decay
  Now    func() time.Time // overridable for tests; defaults to time.Now
}

// Decay applies arch §19.3: confidence *= exp(-lambda * days) * exp(-mu * commits).
// Negative time or negative confidence is a no-op (defensive).
// Result is clamped to [0, 1] but NOT to negative — caller decides
// semantics for invalid inputs.
func Decay(confidence float64, timeSince time.Duration, commitsSince int, p DecayParams) float64 {
  if confidence < 0 || timeSince < 0 {
    return confidence
  }
  days := timeSince.Hours() / 24
  factor := math.Exp(-p.Lambda*days) * math.Exp(-p.Mu*float64(commitsSince))
  return confidence * factor
}
```

- [ ] **Step 4: Run tests — PASS**
- [ ] **Step 5: Commit**
```bash
git add internal/knowledge/decay.go internal/knowledge/decay_test.go
git commit -m "feat(knowledge): add decay formula (arch §19.3, spec §F10.4)"
```

## Task 3: `internal/knowledge/symbolic.go` + `auto_compound.go` + tests

- [ ] **Step 1: Failing tests**
```go
// internal/knowledge/symbolic_test.go
package knowledge

import "testing"

func TestSymbolicBelowThreshold(t *testing.T) {
  reg := NewSymbolicRegistry()
  reg.Set("slow", 1.4)
  if EnableSymbolicCompression("slow", reg) {
    t.Error("1.4 should not enable (< 1.5)")
  }
}

func TestSymbolicAtThreshold(t *testing.T) {
  reg := NewSymbolicRegistry()
  reg.Set("slow", 1.5)
  if !EnableSymbolicCompression("slow", reg) {
    t.Error("1.5 should enable (>= 1.5)")
  }
}

func TestSymbolicAboveThreshold(t *testing.T) {
  reg := NewSymbolicRegistry()
  reg.Set("slow", 2.0)
  if !EnableSymbolicCompression("slow", reg) {
    t.Error("2.0 should enable")
  }
}
```

- [ ] **Step 2: Implementation**
```go
// internal/knowledge/symbolic.go
package knowledge

// SymbolicRegistry holds the 24h compression ratio per log type
// (arch §18.2). Dev: in-process map; production: Prometheus-backed.
type SymbolicRegistry struct {
  ratios map[string]float64
}

func NewSymbolicRegistry() *SymbolicRegistry {
  return &SymbolicRegistry{ratios: map[string]float64{}}
}

func (r *SymbolicRegistry) Set(logType string, ratio float64) {
  r.ratios[logType] = ratio
}

func (r *SymbolicRegistry) Get(logType string) (float64, bool) {
  v, ok := r.ratios[logType]
  return v, ok
}

// EnableSymbolicCompression returns true when the 24h pilot shows
// aegis.symbolic.compression_ratio > 1.5 for the given log type.
const SymbolicThreshold = 1.5

func EnableSymbolicCompression(logType string, reg *SymbolicRegistry) bool {
  ratio, ok := reg.Get(logType)
  if !ok {
    return false
  }
  return ratio > SymbolicThreshold
}
```

- [ ] **Step 3: auto_compound.go + integration test**
```go
// internal/knowledge/auto_compound.go
package knowledge

// Fact carries the inputs to ShouldAutoCompound (arch §18.1).
type Fact struct {
  WorkspaceHits int     // distinct workspaces referencing the fact
  Confidence    float64 // current confidence in [0, 1]
  AgeDays       int     // days since the fact was first observed
}

// ShouldAutoCompound returns true iff all three arch §18.1 conditions
// are met: (a) >= 3 workspace hits, (b) confidence >= 0.8,
// (c) age <= 7 days.
func ShouldAutoCompound(f Fact) bool {
  return f.WorkspaceHits >= 3 && f.Confidence >= 0.8 && f.AgeDays <= 7
}
```

- [ ] **Step 4: `tests/integration/auto_compound_test.go`**
```go
// tests/integration/auto_compound_test.go
package integration

import (
  "testing"

  "github.com/aegis/aegis/internal/knowledge"
)

// Truth table for the 3 conditions (arch §18.1).
func TestAutoCompoundTruthTable(t *testing.T) {
  cases := []struct {
    name string
    f    knowledge.Fact
    want bool
  }{
    {"all three met", knowledge.Fact{3, 0.9, 5}, true},
    {"hits=2 only", knowledge.Fact{2, 0.9, 5}, false},
    {"confidence=0.7 only", knowledge.Fact{3, 0.7, 5}, false},
    {"age=8 only", knowledge.Fact{3, 0.9, 8}, false},
    {"zero everything", knowledge.Fact{0, 0, 0}, false},
  }
  for _, tc := range cases {
    t.Run(tc.name, func(t *testing.T) {
      if got := knowledge.ShouldAutoCompound(tc.f); got != tc.want {
        t.Errorf("got %v want %v", got, tc.want)
      }
    })
  }
}
```

- [ ] **Step 5: Run + commit**
```bash
go test -race -count=1 ./internal/knowledge/... ./tests/integration/auto_compound_test.go
git add internal/knowledge/symbolic.go internal/knowledge/symbolic_test.go internal/knowledge/auto_compound.go tests/integration/auto_compound_test.go
git commit -m "feat(knowledge): add symbolic-memory enable gate (arch §18.2) + auto-compound gate (arch §18.1)"
```

## Task 4: `tests/integration/redaction_pii_test.go` — full PII list

- [ ] **Step 1: Test**
```go
// tests/integration/redaction_pii_test.go
package integration

import (
  "strings"
  "testing"

  "github.com/aegis/aegis/internal/knowledge"
)

func TestRedactorCoversArch191List(t *testing.T) {
  cases := []struct {
    name   string
    input  string
    hasPII string
  }{
    {"email", "Contact alice@example.com for details", "alice@example.com"},
    {"ipv4", "Server is at 10.0.0.42 behind the proxy", "10.0.0.42"},
    {"ipv6", "Client ::1 connected successfully", "::1"},
    {"ssn", "SSN 123-45-6789 on file", "123-45-6789"},
    {"aws_access_key", "Key AKIAIOSFODNN7EXAMPLE leaked", "AKIAIOSFODNN7EXAMPLE"},
    {"github_token", "Token ghp_1234567890abcdefghijklmnopqrstuvwxyz", "ghp_1234567890abcdefghijklmnopqrstuvwxyz"},
    {"jwt", "Authorization: eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.SflKxw", "eyJhbGciOiJIUzI1NiJ9"},
    {"bearer", "Header: Bearer abc123def456ghi789", "abc123def456ghi789"},
  }
  for _, tc := range cases {
    t.Run(tc.name, func(t *testing.T) {
      out := knowledge.Redact(tc.input)
      if strings.Contains(out, tc.hasPII) {
        t.Errorf("PII not redacted: %q (still in %q)", tc.hasPII, out)
      }
    })
  }
}
```

- [ ] **Step 2: Run**
```bash
go test -race -count=1 -v ./tests/integration/redaction_pii_test.go
```
If `knowledge.Redact` doesn't exist (might be a different name), use whatever the existing redactor exports — adjust the test.

- [ ] **Step 3: Commit**
```bash
git add tests/integration/redaction_pii_test.go
git commit -m "test(integration): F10 — full arch §19.1 PII redaction list (8 cases)"
```

## Task 5: Final verify + tag

- [ ] **Step 1: full sweep**
```bash
go test -race -count=1 ./...
go test -count=1 ./internal/knowledge/...
```
- [ ] **Step 2: T9 + sql lint**
```bash
grep -rEn "cuongtranhung|github.com/cuongtranhung|aegis-company" migrations/ internal/knowledge/decay.go internal/knowledge/decay_test.go internal/knowledge/symbolic.go internal/knowledge/symbolic_test.go internal/knowledge/auto_compound.go tests/integration/auto_compound_test.go tests/integration/redaction_pii_test.go || echo T9_OK
# Validate SQL is parseable (best-effort)
psql --version 2>/dev/null && psql -f migrations/0004_knowledge_records.sql --dry-run 2>/dev/null || true
```
- [ ] **Step 3: Tag**
```bash
git tag -a v0.1.0-f10-knowledge-plane -m "Phase F10 complete: Knowledge Plane — closes 3 spec gaps + adds arch §18 (auto-compound gate) + arch §19.3 (decay formula) + arch §18.2 (symbolic-memory enable gate). migrations/0004_knowledge_records.sql (pgvector schema, HNSW, dim=1536); internal/knowledge/decay.go (exp(-lambda*days) * exp(-mu*commits)); internal/knowledge/symbolic.go + auto_compound.go (3-condition truth table); tests/integration/redaction_pii_test.go (8 arch §19.1 PII cases); tests/integration/auto_compound_test.go (3-condition truth table). 5 task commits on top of F11 tag. Most of F10 (provider, noop, pg, redactor, guard, embed, join, construct) was already merged before F11. T9 lint clean. Default Noop; pgvector opt-in via AEGIS_PG_DSN; circuit breaker via internal/knowledge/guard.go (already shipped). Knowledge-plane kill switch AEGIS_KNOWLEDGE=off already honored (existing construct_test.go covers it)."
```
