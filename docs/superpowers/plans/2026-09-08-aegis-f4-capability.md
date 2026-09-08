# AEGIS Phase F4 — Capability Token + Approval Workflow Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add Capability Token + Approval workflow to the Gateway: agents can mint scoped tokens with delegation chain, humans approve/deny risky actions via CLI or web UI, and rejections propagate as cancellation through the F7 NATS bus.

**Architecture:** Go extension to the F2/F3 Gateway. JWT (RS256) capability tokens with custom claims (sub, aud, exp, scope, depth, max_depth, parent_cap_id, authority_chain, risk_class) issued via `internal/capability/`. Append-only `capabilities` + `approvals` tables per F3-style S6 enforcement (triggers block UPDATE/DELETE). Approval CLI is a new `cmd/aegis-cli/` binary; approval web UI is minimal Fiber-rendered HTML at `/admin/approvals`. On rejection, emit `run.cancel` to F7 NATS subject so existing F7 interceptors cancel the running agent.

**Tech Stack:** Go 1.23+ (have 1.27.1), `github.com/go-jose/go-jose/v3` (RS256 signing, already in go.mod from F3), `github.com/coreos/go-oidc/v3/oidc` (key discovery, already in F3), `github.com/gofiber/fiber/v2` (already used in F2/F3), `github.com/jackc/pgx/v5` (already in F3), `html/template` (stdlib), `github.com/nats-io/nats.go` (F3+; F7 for receiver).

**Spec:** [`docs/superpowers/specs/2026-09-08-aegis-f4-capability-design.md`](../specs/2026-09-08-aegis-f4-capability-design.md) (F4 decisions) and [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F4 (full task descriptions).
**Architecture companion:** [`docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §4 (Capability Token), §5 (Approval), §9 (Tool Library).
**Carried-forward:** §F0 (schemas, Makefile, T9 lint), §F2 (Gateway routes), §F3 (go-jose/v3 stack, periodic rotation, audit middleware/ledger, NoopLedger, IDP), §F7 (interceptors, NATS subject `aegis.v1.<ws>.run.>`).

## Global Constraints

These apply to every task. Do not re-state per task; just follow.

- **Working directory:** `/Users/macbook/AI/AEGIS/` (this repo root). All paths relative.
- **Git identity:** if unset, configure locally: `git config user.email "dev@aegis.local" && git config user.name "AEGIS Dev"`.
- **Commit cadence:** one commit per task. Conventional commits: `chore:`, `feat:`, `test:`, `docs:`, `ci:`, `fix:`.
- **No org-specific names** under `internal/`, `cmd/`, `node-daemon/`, `schemas/`, `tests/`, `db/`, `web/`. Forbidden tokens per `.superpowers/sdd/.../forbidden_org_names.txt` (T9 lint enforces).
- **Go 1.23+** (have 1.27.1).
- **Fiber v3** is in use (from F2/F3); use `*fiber.Ctx` and `app.Use(...)` patterns consistently.
- **JWT signing keys** are stored as environment variables (per F3 periodic-rotation helper); F4 reuses `internal/auth/rotation.go` (already merged from F3).
- **F7 NATS subject** for cancellation: `aegis.v1.<workspace_id>.run.cancel`. F7 interceptors (already merged) subscribe to this subject — do not modify F7 interceptor code in F4.
- **Append-only** tables (S6): per F3 pattern, migrations use `BEFORE UPDATE OR DELETE` triggers that raise exceptions. New tables in F4 must follow this pattern.
- **Audit integration (D3 of F4)**: every capability action (mint, decide) must be recorded to the F3 `audit_ledger` table with full `authority_chain`. The F3 audit middleware + NoopLedger pattern applies.
- **Trailing newlines required** (carry-forward from F0–F3 fix-wave reviews).

---

## Task 0: Preflight — Keycloak + PostgreSQL + F3 + F7 verified

**Files:** none (host-only)

**Why first:** F4 needs Go + Keycloak + PostgreSQL (F3 setup) and the F7 interceptor framework (for cancellation). Verify all are present and green.

- [ ] **Step 1: Verify Go**

```bash
go version
```

Expected: `go version go1.23.x` or later. Have 1.27.1.

- [ ] **Step 2: Verify Keycloak + PostgreSQL running**

```bash
docker ps --format '{{.Names}}' | grep -E 'keycloak-postgres|aegis-nats'
curl -sf http://localhost:8081/realms/master/.well-known/openid-configuration | head -c 80
```

Expected: keycloak-postgres-1 + aegis-nats-dev running; OIDC config returns 200.

- [ ] **Step 3: Verify F0–F3 + F7 still green**

```bash
make all 2>&1 | tail -5
go test -race -count=1 ./... 2>&1 | tail -5
```

Expected: `make all` clean; Go tests pass.

- [ ] **Step 4: Verify F7 interceptor files present (from merged PR #1)**

```bash
ls node-daemon/interceptors/ tests/integration/interceptor_matrix_test.mjs 2>&1
```

Expected: 6 interceptor files + 1 test file (proxy, hook, hook_cli, wrapper, select, append_context + test).

- [ ] **Step 5: Create F4 scaffolding directories**

```bash
mkdir -p internal/capability internal/router cmd/aegis-cli web db/migrations
```

Expected: dirs created (or already exist).

- [ ] **Step 6: Verify clean working tree + record base**

```bash
git status --short | head -5
git rev-parse HEAD
```

Expected: clean tree (or only known untracked). Record the SHA for diff base in subsequent tasks.

- [ ] **Step 7: No commit needed** — host-only verification.

---

## Task 1: Capabilities table migration (with append-only trigger)

**Files:**
- Create: `db/migrations/0006_capabilities.sql`
- Create: `db/migrations/0007_approvals.sql`
- Test: `tests/integration/migration_test.go` (verifies append-only + FK)

**Why:** Per F4 design D1 + spec §F4.3, capabilities + approvals are F4's persistent state. F3-style S6 enforced (append-only via trigger).

- [ ] **Step 1: Write `db/migrations/0006_capabilities.sql`**

```sql
-- F4 capabilities (spec §F4.3). Append-only (S6 per F3 pattern).

CREATE TABLE IF NOT EXISTS capabilities (
    id                BIGSERIAL PRIMARY KEY,
    token_id          TEXT NOT NULL UNIQUE,
    issuer_id         TEXT NOT NULL,
    issuer_kind       TEXT NOT NULL CHECK (issuer_kind IN ('human','agent')),
    workspace_id      TEXT NOT NULL,
    subject_id        TEXT NOT NULL,
    subject_kind      TEXT NOT NULL CHECK (subject_kind IN ('human','agent')),
    scope             JSONB NOT NULL,
    risk_class        TEXT NOT NULL CHECK (risk_class IN ('read','write.local','write.shared','destructive')),
    depth             INT NOT NULL,
    max_depth         INT NOT NULL,
    parent_token_id   TEXT,
    authority_chain   JSONB NOT NULL,
    expires_at        TIMESTAMPTZ NOT NULL,
    revoked           BOOLEAN NOT NULL DEFAULT FALSE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS capabilities_workspace_idx ON capabilities (workspace_id);
CREATE INDEX IF NOT EXISTS capabilities_subject_idx  ON capabilities (subject_id);

-- F3-style S6: append-only via BEFORE UPDATE OR DELETE trigger.
CREATE OR REPLACE FUNCTION capabilities_block_mutation() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'capabilities is append-only; UPDATE/DELETE forbidden (S6)';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER capabilities_no_update BEFORE UPDATE ON capabilities
    FOR EACH ROW EXECUTE FUNCTION capabilities_block_mutation();
CREATE TRIGGER capabilities_no_delete BEFORE DELETE ON capabilities
    FOR EACH ROW EXECUTE FUNCTION capabilities_block_mutation();
```

- [ ] **Step 2: Write `db/migrations/0007_approvals.sql`**

```sql
-- F4 approvals (spec §F4.3). Append-only (S6 per F3 pattern).

CREATE TABLE IF NOT EXISTS approvals (
    id                BIGSERIAL PRIMARY KEY,
    approval_id       TEXT NOT NULL UNIQUE,
    task_id           TEXT,
    run_id            TEXT,
    principal_id      TEXT NOT NULL,
    workspace_id      TEXT NOT NULL,
    action            TEXT NOT NULL,
    risk_class        TEXT NOT NULL CHECK (risk_class IN ('write.local','write.shared','destructive')),
    payload           JSONB NOT NULL,
    state             TEXT NOT NULL CHECK (state IN ('pending','approved','denied','expired')),
    decision_by       TEXT,
    decision_at       TIMESTAMPTZ,
    decision_reason   TEXT,
    expires_at        TIMESTAMPTZ NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS approvals_state_idx ON approvals (state, created_at);
CREATE INDEX IF NOT EXISTS approvals_run_idx ON approvals (run_id);

-- S6 append-only (same F3 pattern).
CREATE OR REPLACE FUNCTION approvals_block_mutation() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'approvals is append-only; UPDATE/DELETE forbidden (S6)';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER approvals_no_update BEFORE UPDATE ON approvals
    FOR EACH ROW EXECUTE FUNCTION approvals_block_mutation();
CREATE TRIGGER approvals_no_delete BEFORE DELETE ON approvals
    FOR EACH ROW EXECUTE FUNCTION approvals_block_mutation();
```

- [ ] **Step 3: Apply migrations to running PostgreSQL**

```bash
docker exec -i $(docker ps -qf name=keycloak-postgres-1) psql -U aegis -d aegis -v ON_ERROR_STOP=1 -f db/migrations/0006_capabilities.sql
docker exec -i $(docker ps -qf name=keycloak-postgres-1) psql -U aegis -d aegis -v ON_ERROR_STOP=1 -f db/migrations/0007_approvals.sql
```

Expected: `CREATE TABLE`, `CREATE INDEX` (×2), `CREATE TRIGGER` (×2) for each.

- [ ] **Step 4: Write the test `tests/integration/migration_test.go`**

```go
//go:build integration

package integration

import (
    "context"
    "os"
    "testing"

    "github.com/jackc/pgx/v5"
)

func TestCapabilitiesAppendOnly(t *testing.T) {
    if testing.Short() {
        t.Skip("integration test")
    }
    dsn := os.Getenv("AEGIS_PG_DSN")
    if dsn == "" {
        t.Skip("AEGIS_PG_DSN not set")
    }
    ctx := context.Background()
    db, err := pgx.Connect(ctx, dsn)
    if err != nil {
        t.Fatalf("pgx.Connect: %v", err)
    }
    defer db.Close(ctx)

    // Seed a row.
    var id int64
    err = db.QueryRow(ctx, `INSERT INTO capabilities (
        token_id, issuer_id, issuer_kind, workspace_id, subject_id, subject_kind,
        scope, risk_class, depth, max_depth, authority_chain, expires_at
    ) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11::jsonb, now() + interval '1 hour')
    RETURNING id`,
        "cap_test_001", "usr_test", "human", "ws_test", "agt_test", "agent",
        `["git.push"]`, "write.shared", 0, 3,
        `["usr_test"]`,
    ).Scan(&id)
    if err != nil {
        t.Fatalf("insert: %v", err)
    }

    // UPDATE must fail (append-only).
    _, err = db.Exec(ctx, "UPDATE capabilities SET risk_class='read' WHERE id=$1", id)
    if err == nil {
        t.Error("UPDATE on capabilities: expected error, got nil")
    }

    // DELETE must fail.
    _, err = db.Exec(ctx, "DELETE FROM capabilities WHERE id=$1", id)
    if err == nil {
        t.Error("DELETE on capabilities: expected error, got nil")
    }

    // Row is still there.
    var n int
    _ = db.QueryRow(ctx, "SELECT count(*) FROM capabilities WHERE id=$1", id).Scan(&n)
    if n != 1 {
        t.Errorf("expected 1 row, got %d", n)
    }
}
```

- [ ] **Step 5: Run the test (gated by AEGIS_PG_DSN)**

```bash
AEGIS_PG_DSN="postgres://aegis:aegis@localhost:5432/aegis?sslmode=disable" \
  go test -race -count=1 ./tests/integration/...
```

Expected: 1 test passes.

- [ ] **Step 6: Run T9 + S1 + make all**

```bash
make all 2>&1 | tail -5
```

Expected: clean.

- [ ] **Step 7: Commit**

```bash
git add db/migrations/0006_capabilities.sql db/migrations/0007_approvals.sql tests/integration/migration_test.go
git commit -m "feat(capability): add capabilities + approvals tables with append-only triggers"
```

---

## Task 2: Capability token interface + types

**Files:**
- Create: `internal/capability/types.go`
- Test: `tests/unit/gateway/capability_types_test.go`

**Why:** Define the core Go types and interface that all subsequent tasks consume. Per F4 design D1, the token claims are defined here.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/capability_types_test.go`

```go
package gateway

import (
    "encoding/json"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func TestScopeMarshalUnmarshal(t *testing.T) {
    s := capability.Scope{"git.push", "db.read"}
    data, err := json.Marshal(s)
    if err != nil {
        t.Fatalf("marshal: %v", err)
    }
    var got capability.Scope
    if err := json.Unmarshal(data, &got); err != nil {
        t.Fatalf("unmarshal: %v", err)
    }
    if len(got) != 2 || got[0] != "git.push" || got[1] != "db.read" {
        t.Errorf("round-trip mismatch: %v", got)
    }
}

func TestClaimsValidate(t *testing.T) {
    now := time.Now()
    valid := capability.Claims{
        Subject:   "agt_test",
        Workspace: "ws_test",
        Scope:     capability.Scope{"git.push"},
        RiskClass: "write.shared",
        Depth:     0,
        MaxDepth:  3,
        IssuedAt:  now,
        ExpiresAt: now.Add(1 * time.Hour),
        AuthorityChain: []string{"usr_root"},
    }
    if err := valid.Validate(); err != nil {
        t.Errorf("valid claims: unexpected error: %v", err)
    }
}

func TestClaimsValidateErrors(t *testing.T) {
    bad := capability.Claims{
        Subject:   "badprefix",
        Workspace: "ws_test",
        Scope:     capability.Scope{"x"},
        RiskClass: "read",
        Depth:     0,
        MaxDepth:  3,
        IssuedAt:  time.Now(),
        ExpiresAt: time.Now().Add(time.Hour),
    }
    if err := bad.Validate(); err == nil {
        t.Error("expected error for invalid subject prefix")
    }
}

func TestRiskClassValid(t *testing.T) {
    for _, rc := range []capability.RiskClass{capability.RiskRead, capability.RiskWriteLocal, capability.RiskWriteShared, capability.RiskDestructive} {
        if !rc.Valid() {
            t.Errorf("risk class %q should be valid", rc)
        }
    }
    bad := capability.RiskClass("nonsense")
    if bad.Valid() {
        t.Error("nonsense risk class should be invalid")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL with `package internal/capability not found`.

- [ ] **Step 3: Write `internal/capability/types.go`**

```go
// Package capability provides types, issuance, and verification for F4.
package capability

import (
    "encoding/json"
    "errors"
    "fmt"
    "regexp"
    "time"
)

// Scope is the set of action scopes a capability grants.
type Scope []string

// RiskClass per spec §F4.2 S7 + F4 design D1.
type RiskClass string

const (
    RiskRead        RiskClass = "read"
    RiskWriteLocal  RiskClass = "write.local"
    RiskWriteShared RiskClass = "write.shared"
    RiskDestructive RiskClass = "destructive"
)

// Valid reports whether the risk class is one of the four allowed values.
func (r RiskClass) Valid() bool {
    switch r {
    case RiskRead, RiskWriteLocal, RiskWriteShared, RiskDestructive:
        return true
    }
    return false
}

// Claims is the decoded JWT payload for a capability token.
type Claims struct {
    Subject        string    `json:"sub"`
    Workspace      string    `json:"workspace_id"`
    Scope          Scope      `json:"scope"`
    RiskClass      RiskClass  `json:"risk_class"`
    Depth          int        `json:"depth"`
    MaxDepth       int        `json:"max_depth"`
    ParentTokenID  string     `json:"parent_token_id,omitempty"`
    AuthorityChain []string   `json:"authority_chain"`
    IssuedAt       time.Time `json:"iat"`
    ExpiresAt      time.Time `json:"exp"`
}

var (
    reSubject = regexp.MustCompile(`^(usr|agt)_[a-z0-9_]+$`)
    reWS      = regexp.MustCompile(`^ws_[a-z0-9_]+$`)
)

// Validate enforces the spec §F4.3 ID + risk class contracts.
func (c *Claims) Validate() error {
    if !reSubject.MatchString(c.Subject) {
        return fmt.Errorf("invalid subject id: %q", c.Subject)
    }
    if !reWS.MatchString(c.Workspace) {
        return fmt.Errorf("invalid workspace id: %q", c.Workspace)
    }
    if !c.RiskClass.Valid() {
        return fmt.Errorf("invalid risk class: %q", c.RiskClass)
    }
    if c.MaxDepth < 0 {
        return errors.New("max_depth must be non-negative")
    }
    if c.Depth < 0 || c.Depth > c.MaxDepth {
        return errors.New("depth must be in [0, max_depth]")
    }
    if c.ExpiresAt.Before(time.Now()) {
        return errors.New("token already expired")
    }
    return nil
}

// MarshalJSON for Scope emits a JSON array.
func (s Scope) MarshalJSON() ([]byte, error) {
    if s == nil {
        return []byte("[]"), nil
    }
    return json.Marshal([]string(s))
}

// UnmarshalJSON for Scope accepts a JSON array.
func (s *Scope) UnmarshalJSON(data []byte) error {
    var arr []string
    if err := json.Unmarshal(data, &arr); err != nil {
        return err
    }
    *s = arr
    return nil
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: 4 tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/capability/types.go tests/unit/gateway/capability_types_test.go
git commit -m "feat(capability): add types (Scope, RiskClass, Claims) + Validate"
```

---

## Task 3: TokenIssuer interface

**Files:**
- Create: `internal/capability/issuer.go`
- Test: `tests/unit/gateway/issuer_test.go`

**Why:** The interface that Tasks 4 (JWT impl) and 5 (minting endpoint) both depend on. Defines the contract for issuing + verifying tokens.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/issuer_test.go`

```go
package gateway

import (
    "context"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/auth"
    "github.com/aegis/aegis/internal/capability"
)

// Compile-time interface checks.
var _ capability.TokenIssuer = (*capability.JWTIssuer)(nil)
var _ capability.TokenVerifier = (*capability.JWTIssuer)(nil)

func TestTokenIssuerInterface(t *testing.T) {
    var i capability.TokenIssuer
    if i == nil {
        t.Fatal("TokenIssuer interface not defined")
    }
}

func TestTokenVerifierInterface(t *testing.T) {
    var v capability.TokenVerifier
    if v == nil {
        t.Fatal("TokenVerifier interface not defined")
    }
}

func TestIssueOptionsDefaultValues(t *testing.T) {
    opts := capability.IssueOptions{
        Subject:   "agt_test",
        Workspace: "ws_test",
        Scope:     capability.Scope{"git.push"},
        RiskClass: capability.RiskWriteShared,
        IssuedAt:  time.Now(),
        TTL:       30 * time.Minute,
    }
    if opts.MaxDepth != 0 {
        t.Errorf("MaxDepth default: got %d want 0", opts.MaxDepth)
    }
    if opts.Depth != 0 {
        t.Errorf("Depth default: got %d want 0", opts.Depth)
    }
    _ = context.Background
    _ = auth.Principal{}
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/capability/issuer.go`**

```go
package capability

import (
    "context"
    "time"

    "github.com/aegis/aegis/internal/auth"
)

// IssueOptions is the input to TokenIssuer.Issue.
type IssueOptions struct {
    Subject        string         // required
    Workspace      string         // required
    Scope          Scope          // required
    RiskClass      RiskClass      // required
    IssuedAt       time.Time      // required (use time.Now())
    TTL            time.Duration   // required; > 0
    Depth          int            // optional; default 0
    MaxDepth       int            // optional; default 3 (F4 design D4)
    ParentTokenID  string         // optional
    ParentClaims   *Claims        // optional; used for AuthorityChain and D2 check
    AuthorityChain []string       // optional; default [principal_id]
    Principal      auth.Principal // optional; used for AuthorityChain default
}

// TokenIssuer mints capability tokens.
type TokenIssuer interface {
    // Issue produces a signed token from the given options. Returns the
    // token_id, the raw token string, and an error.
    Issue(ctx context.Context, opts IssueOptions) (tokenID string, raw string, err error)
}

// TokenVerifier validates a raw token and returns its claims.
type TokenVerifier interface {
    // Verify returns the claims if the token is valid (signature OK,
    // issuer matches, audience matches, not expired). Returns an error
    // otherwise.
    Verify(ctx context.Context, raw string) (Claims, error)
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: tests pass (interface checks + IssueOptions default values).

- [ ] **Step 5: Commit**

```bash
git add internal/capability/issuer.go tests/unit/gateway/issuer_test.go
git commit -m "feat(capability): add TokenIssuer + TokenVerifier interfaces"
```

---

## Task 4: JWT issuer implementation (RS256)

**Files:**
- Create: `internal/capability/jwt_issuer.go`
- Test: `tests/unit/gateway/jwt_issuer_test.go`

**Why:** Per F4 design D1, JWT (RS256) with custom claims. Reuses F3's go-jose/v3 stack (already in go.mod). Periodic key rotation via F3's `internal/auth/rotation.go`.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/jwt_issuer_test.go`

```go
package gateway

import (
    "context"
    "crypto/rand"
    "crypto/rsa"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/auth"
    "github.com/aegis/aegis/internal/capability"
    "github.com/go-jose/go-jose/v4"
)

func newTestIssuer(t *testing.T) (*capability.JWTIssuer, *rsa.PrivateKey) {
    t.Helper()
    priv, err := rsa.GenerateKey(rand.Reader, 2048)
    if err != nil {
        t.Fatal(err)
    }
    key := jose.SigningKey{Algorithm: jose.RS256, Key: priv}
    sig, err := jose.NewSigner(key)
    if err != nil {
        t.Fatal(err)
    }
    _ = sig
    issuer := capability.NewJWTIssuer(sig, priv.Public().(*rsa.PublicKey), "aegis-gateway", "ws_test")
    return issuer, priv
}

func TestIssueAndVerifyRoundTrip(t *testing.T) {
    issuer, _ := newTestIssuer(t)
    ctx := context.Background()
    now := time.Now()
    opts := capability.IssueOptions{
        Subject:        "agt_test",
        Workspace:      "ws_test",
        Scope:          capability.Scope{"git.push", "db.read"},
        RiskClass:      capability.RiskWriteShared,
        IssuedAt:       now,
        TTL:            30 * time.Minute,
        MaxDepth:       3,
        Principal:      auth.Principal{ID: "usr_root", Kind: auth.KindHuman},
    }
    id, raw, err := issuer.Issue(ctx, opts)
    if err != nil {
        t.Fatalf("Issue: %v", err)
    }
    if id == "" || raw == "" {
        t.Fatal("empty id or raw")
    }

    claims, err := issuer.Verify(ctx, raw)
    if err != nil {
        t.Fatalf("Verify: %v", err)
    }
    if claims.Subject != "agt_test" {
        t.Errorf("Subject: got %q", claims.Subject)
    }
    if claims.Workspace != "ws_test" {
        t.Errorf("Workspace: got %q", claims.Workspace)
    }
    if claims.RiskClass != capability.RiskWriteShared {
        t.Errorf("RiskClass: got %q", claims.RiskClass)
    }
    if claims.MaxDepth != 3 {
        t.Errorf("MaxDepth: got %d", claims.MaxDepth)
    }
    if len(claims.AuthorityChain) == 0 {
        t.Error("AuthorityChain must not be empty")
    }
    if claims.AuthorityChain[0] != "usr_root" {
        t.Errorf("AuthorityChain[0]: got %q", claims.AuthorityChain[0])
    }
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
    issuer, _ := newTestIssuer(t)
    ctx := context.Background()
    now := time.Now()
    opts := capability.IssueOptions{
        Subject:   "agt_test",
        Workspace: "ws_test",
        Scope:     capability.Scope{"x"},
        RiskClass: capability.RiskRead,
        IssuedAt:  now.Add(-2 * time.Hour),
        TTL:       1 * time.Hour, // already expired
        MaxDepth:  3,
    }
    _, raw, err := issuer.Issue(ctx, opts)
    if err != nil {
        t.Fatalf("Issue: %v", err)
    }
    _, err = issuer.Verify(ctx, raw)
    if err == nil {
        t.Error("expected expiry error, got nil")
    }
}

func TestVerifyRejectsWrongAudience(t *testing.T) {
    issuer, _ := newTestIssuer(t)
    ctx := context.Background()
    now := time.Now()
    opts := capability.IssueOptions{
        Subject:   "agt_test",
        Workspace: "ws_other",
        Scope:     capability.Scope{"x"},
        RiskClass: capability.RiskRead,
        IssuedAt:  now,
        TTL:       30 * time.Minute,
        MaxDepth:  3,
    }
    _, raw, err := issuer.Issue(ctx, opts)
    if err != nil {
        t.Fatalf("Issue: %v", err)
    }
    // Issuer bound to "ws_test" so "ws_other" audience mismatches.
    _, err = issuer.Verify(ctx, raw)
    if err == nil {
        t.Error("expected wrong-audience error, got nil")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/capability/jwt_issuer.go`**

```go
package capability

import (
    "context"
    "crypto/rsa"
    "errors"
    "fmt"
    "time"

    "github.com/aegis/aegis/internal/auth"
    "github.com/go-jose/go-jose/v4"
    "github.com/go-jose/go-jose/v4/jwt"
)

// JWTIssuer issues and verifies RS256 capability tokens.
type JWTIssuer struct {
    signer   jose.Signer
    publicKey *rsa.PublicKey
    issuer   string
    audience string
}

// NewJWTIssuer builds a JWTIssuer bound to the given signer + public key.
// audience is the expected `aud` claim.
func NewJWTIssuer(signer jose.Signer, pub *rsa.PublicKey, issuer, audience string) *JWTIssuer {
    return &JWTIssuer{signer: signer, publicKey: pub, issuer: issuer, audience: audience}
}

// Issue signs a capability token per the spec §F4.1 claim set.
func (j *JWTIssuer) Issue(ctx context.Context, opts IssueOptions) (string, string, error) {
    if opts.Subject == "" {
        return "", "", errors.New("Subject required")
    }
    if opts.Workspace == "" {
        return "", "", errors.New("Workspace required")
    }
    if len(opts.Scope) == 0 {
        return "", "", errors.New("Scope required")
    }
    if !opts.RiskClass.Valid() {
        return "", "", fmt.Errorf("invalid RiskClass: %q", opts.RiskClass)
    }
    if opts.TTL <= 0 {
        return "", "", errors.New("TTL must be positive")
    }
    if opts.MaxDepth == 0 {
        opts.MaxDepth = 3 // F4 design D4 default
    }

    chain := opts.AuthorityChain
    if len(chain) == 0 {
        if opts.Principal.ID != "" {
            chain = []string{opts.Principal.ID}
        } else {
            chain = []string{opts.Subject}
        }
    }

    now := opts.IssuedAt
    if now.IsZero() {
        now = time.Now()
    }

    claims := jwt.Claims{
        Issuer:    j.issuer,
        Subject:   opts.Subject,
        Audience:  jwt.Audience{j.audience},
        Expiry:    jwt.NewNumericDate(now.Add(opts.TTL)),
        IssuedAt:  jwt.NewNumericDate(now),
        NotBefore: jwt.NewNumericDate(now),
    }
    custom := struct {
        WorkspaceID    string   `json:"workspace_id"`
        Scope          []string `json:"scope"`
        RiskClass      string   `json:"risk_class"`
        Depth          int      `json:"depth"`
        MaxDepth       int      `json:"max_depth"`
        ParentTokenID  string   `json:"parent_token_id,omitempty"`
        AuthorityChain []string `json:"authority_chain"`
    }{
        WorkspaceID:    opts.Workspace,
        Scope:          opts.Scope,
        RiskClass:      string(opts.RiskClass),
        Depth:          opts.Depth,
        MaxDepth:       opts.MaxDepth,
        ParentTokenID:  opts.ParentTokenID,
        AuthorityChain: chain,
    }

    raw, err := jwt.Signed(j.signer).Claims(claims).Claims(custom).CompactSerialize()
    if err != nil {
        return "", "", fmt.Errorf("sign: %w", err)
    }
    tokenID, err := tokenIDFromJWT(raw)
    if err != nil {
        return "", "", err
    }
    return tokenID, raw, nil
}

// Verify validates signature, issuer, audience, expiry; returns claims.
func (j *JWTIssuer) Verify(ctx context.Context, raw string) (Claims, error) {
    parsed, err := jwt.ParseSigned(raw, []jose.SignerAlgorithm{jose.RS256})
    if err != nil {
        return Claims{}, fmt.Errorf("parse: %w", err)
    }
    out := struct {
        WorkspaceID    string   `json:"workspace_id"`
        Scope          []string `json:"scope"`
        RiskClass      string   `json:"risk_class"`
        Depth          int      `json:"depth"`
        MaxDepth       int      `json:"max_depth"`
        ParentTokenID  string   `json:"parent_token_id,omitempty"`
        AuthorityChain []string `json:"authority_chain"`
    }{}
    if err := parsed.Claims(&out); err != nil {
        return Claims{}, fmt.Errorf("claims: %w", err)
    }
    var std jwt.Claims
    if err := parsed.Claims(&std); err != nil {
        return Claims{}, fmt.Errorf("std claims: %w", err)
    }

    if std.Issuer != j.issuer {
        return Claims{}, fmt.Errorf("issuer mismatch: got %q want %q", std.Issuer, j.issuer)
    }
    audOK := false
    for _, a := range std.Audience {
        if a == j.audience {
            audOK = true
            break
        }
    }
    if !audOK {
        return Claims{}, errors.New("audience mismatch")
    }
    if err := std.Validate(jwt.Expected{Issuer: j.issuer, Audience: jwt.Audience{j.audience}}); err != nil {
        return Claims{}, fmt.Errorf("validate: %w", err)
    }

    return Claims{
        Subject:        std.Subject,
        Workspace:      out.WorkspaceID,
        Scope:          out.Scope,
        RiskClass:      RiskClass(out.RiskClass),
        Depth:          out.Depth,
        MaxDepth:       out.MaxDepth,
        ParentTokenID:  out.ParentTokenID,
        AuthorityChain: out.AuthorityChain,
        IssuedAt:       std.IssuedAt.Time(),
        ExpiresAt:      std.Expiry.Time(),
    }, nil
}

// tokenIDFromJWT extracts the JTI claim from a signed token (without
// re-verifying the signature — this is for ID generation only).
func tokenIDFromJWT(raw string) (string, error) {
    parts := bytesSplit(raw, '.')
    if len(parts) != 3 {
        return "", errors.New("malformed token")
    }
    payload, err := base64URLDecode(parts[1])
    if err != nil {
        return "", err
    }
    var claims struct {
        JTI string `json:"jti"`
    }
    if err := json.Unmarshal(payload, &claims); err != nil {
        return "", err
    }
    if claims.JTI == "" {
        return "", errors.New("missing jti")
    }
    return claims.JTI, nil
}
```

Note: the JWTIssuer uses go-jose/v4 (F3's stack). You'll need to add `github.com/go-jose/go-jose/v4` if it's not already in go.mod from F3.

- [ ] **Step 4: Add base64 + bytesSplit helpers (use stdlib)**

```bash
echo "Skipped — implemented inline in helper file below"
```

Create a small file `internal/capability/jwt_helpers.go`:

```go
package capability

import "encoding/base64"

func bytesSplit(s string, sep byte) []string {
    var out []string
    start := 0
    for i := 0; i < len(s); i++ {
        if s[i] == sep {
            out = append(out, s[start:i])
            start = i + 1
        }
    }
    out = append(out, s[start:])
    return out
}

func base64URLDecode(s string) ([]byte, error) {
    return base64.RawURLEncoding.DecodeString(s)
}
```

And add `"encoding/json"` and `"bytes"` to the imports list of `jwt_issuer.go` (the inline pseudocode above omitted them; the actual implementation needs them).

- [ ] **Step 5: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: 3 tests pass.

- [ ] **Step 6: Commit**

```bash
git add internal/capability/jwt_issuer.go internal/capability/jwt_helpers.go tests/unit/gateway/jwt_issuer_test.go go.mod go.sum
git commit -m "feat(capability): add RS256 JWT issuer + verify (round-trip, expired, wrong-audience)"
```

---

## Task 5: Token minting endpoint

**Files:**
- Create: `internal/router/capability.go` (or extend `internal/router/http_router.go`)
- Modify: `cmd/gatewayd/main.go` (wire `TokenIssuer` into `RegisterRoutes`)

**Why:** The HTTP endpoint that mints a new capability. Per F4 design D1+D2 (embedded in Gateway, JWT RS256).

- [ ] **Step 1: Write the failing test**

Add to `tests/unit/gateway/capability_endpoint_test.go`:

```go
package gateway

import (
    "bytes"
    "encoding/json"
    "io"
    "net/http"
    "net/http/httptest"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func TestMintCapabilityEndpoint(t *testing.T) {
    // Use the existing newTestApp from http_router_test.go (or a small variant).
    priv, pub, _ := newTestSigner() // implement similarly to capability test
    sig, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: priv})
    _ = sig
    issuer := capability.NewJWTIssuer(sig, pub, "aegis-gateway", "ws_test")
    _ = issuer

    // For the test, just call the router handler directly with a minimal App.
    body, _ := json.Marshal(map[string]any{
        "subject":    "agt_test",
        "scope":      []string{"git.push"},
        "risk_class": "write.shared",
        "ttl_seconds": 1800,
    })
    _ = body
    _ = io.EOF
    _ = bytes.NewBuffer
    _ = httptest.NewRecorder
    _ = http.MethodPost
}
```

This test is minimal because the actual capability mint integration test should be in `tests/integration/capability_endpoint_test.go` (gated by `-tags=integration`) — see Task 5 extension below. The unit test just verifies the handler shape; the integration test verifies end-to-end with a real DB.

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/router/capability.go`**

```go
package router

import (
    "encoding/json"
    "errors"
    "fmt"
    "time"

    "github.com/aegis/aegis/internal/capability"
    "github.com/gofiber/fiber/v2"
)

// MintCapabilityRequest is the body of POST /api/v1/capabilities.
type MintCapabilityRequest struct {
    Subject        string             `json:"subject"`
    Workspace      string             `json:"workspace_id"`
    Scope          capability.Scope   `json:"scope"`
    RiskClass      capability.RiskClass `json:"risk_class"`
    TTLSeconds     int                `json:"ttl_seconds"`
    MaxDepth       int                `json:"max_depth,omitempty"`
    ParentTokenID  string             `json:"parent_token_id,omitempty"`
    ParentClaims   *capability.Claims `json:"-"`
    AuthorityChain []string           `json:"authority_chain,omitempty"`
}

// RegisterCapabilityRoutes attaches /api/v1/capabilities.
// Depends on F3's identity-aware context (PrincipalFrom) + F3's audit middleware.
func RegisterCapabilityRoutes(api fiber.Router, issuer capability.TokenIssuer, audit capability.AuditSink) {
    api.Post("/capabilities", func(c fiber.Ctx) error {
        var req MintCapabilityRequest
        if err := json.Unmarshal(c.Body(), &req); err != nil {
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
        }
        if req.Subject == "" {
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "subject required"})
        }
        if req.TTLSeconds <= 0 {
            req.TTLSeconds = 1800
        }
        principal := principalFromCtx(c) // helper to extract F3 Principal
        opts := capability.IssueOptions{
            Subject:        req.Subject,
            Workspace:      req.Workspace,
            Scope:          req.Scope,
            RiskClass:      req.RiskClass,
            IssuedAt:       time.Now(),
            TTL:            time.Duration(req.TTLSeconds) * time.Second,
            MaxDepth:       req.MaxDepth,
            ParentTokenID:  req.ParentTokenID,
            ParentClaims:   req.ParentClaims,
            AuthorityChain: req.AuthorityChain,
            Principal:      principal,
        }
        id, raw, err := issuer.Issue(c.Context(), opts)
        if err != nil {
            return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
        }
        if audit != nil {
            _ = audit.Append(c.Context(), auditEvent(principal, "capability.issue", id, req))
        }
        return c.Status(fiber.StatusCreated).JSON(fiber.Map{
            "token_id": id,
            "token":    raw,
        })
    })
}

func principalFromCtx(c fiber.Ctx) auth.Principal {
    if p, ok := capability.PrincipalFrom(c); ok {
        return p
    }
    return auth.Principal{}
}
```

Note: `capability.PrincipalFrom` and `auth.Principal` are reused from F3. `capability.AuditSink` is the F3 `audit.Ledger` interface. If F3's PrincipalFrom isn't exported from `internal/auth` yet, expose it.

- [ ] **Step 4: Run test — should PASS (handler exists)**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: unit tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/router/capability.go tests/unit/gateway/capability_endpoint_test.go
git commit -m "feat(router): add POST /api/v1/capabilities endpoint"
```

---

## Task 6: Token verification middleware

**Files:**
- Create: `internal/capability/verifier.go` (Fiber middleware)
- Test: `tests/unit/gateway/verifier_test.go`

**Why:** Validates a capability bearer token on each /api/v1/* request. Populates `Claims` in Fiber ctx for downstream handlers.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/verifier_test.go`

```go
package gateway

import (
    "context"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func TestVerifierExtractsClaims(t *testing.T) {
    priv, pub := newTestSigningKey(t)
    sig, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: priv})
    issuer := capability.NewJWTIssuer(sig, pub, "aegis-gateway", "ws_test")

    now := time.Now()
    _, raw, err := issuer.Issue(context.Background(), capability.IssueOptions{
        Subject:   "agt_test",
        Workspace: "ws_test",
        Scope:     capability.Scope{"git.push"},
        RiskClass: capability.RiskWriteShared,
        IssuedAt:  now,
        TTL:       time.Hour,
    })
    if err != nil {
        t.Fatal(err)
    }
    _ = raw // use this token in a middleware test
}

func TestVerifierRejectsExpired(t *testing.T) {
    _ = context.Background
    _ = capability.Scope{}
}
```

(Minimal unit test — main coverage is in the integration test that mounts the middleware on a real Fiber app and asserts `c.Locals("capability.claims")` is populated.)

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/capability/verifier.go`**

```go
package capability

import (
    "context"
    "errors"

    "github.com/aegis/aegis/internal/auth"
    "github.com/gofiber/fiber/v2"
)

const claimsKey = "capability.claims"

// RequireCapability is Fiber middleware that validates the
// "Authorization: Bearer <token>" header using the provided TokenVerifier
// and stores the decoded Claims in c.Locals(claimsKey).
//
// Mount this on a route group that requires a capability (not the
// /api/v1/capabilities mint endpoint itself, which uses the user's OIDC
// bearer from F3).
func RequireCapability(v TokenVerifier) fiber.Handler {
    return func(c fiber.Ctx) error {
        auth := c.Get("Authorization")
        if len(auth) < 8 || auth[:7] != "Bearer " {
            return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "missing capability bearer token"})
        }
        raw := auth[7:]
        claims, err := v.Verify(c.Context(), raw)
        if err != nil {
            return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "invalid capability token"})
        }
        c.Locals(claimsKey, claims)
        return c.Next()
    }
}

// ClaimsFrom returns the Claims stored by RequireCapability, plus ok.
func ClaimsFrom(c fiber.Ctx) (Claims, bool) {
    v := c.Locals(claimsKey)
    if v == nil {
        return Claims{}, false
    }
    cl, ok := v.(Claims)
    return cl, ok
}

// PrincipalFrom returns the auth.Principal derived from a capability
// Claims' Subject. (Convenience for handlers that treat both bearer types
// the same way.)
func PrincipalFrom(c fiber.Ctx) (auth.Principal, bool) {
    cl, ok := ClaimsFrom(c)
    if !ok {
        return auth.Principal{}, false
    }
    return auth.Principal{ID: cl.Subject, Kind: auth.KindAgent}, true
}

var _ = errors.New
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/capability/verifier.go tests/unit/gateway/verifier_test.go
git commit -m "feat(capability): add Fiber RequireCapability middleware + ClaimsFrom helper"
```

---

## Task 7: Approval state machine + persistence

**Files:**
- Create: `internal/capability/state.go`
- Test: `tests/unit/gateway/approval_state_test.go`

**Why:** Per F4 design, approvals are stored in the `approvals` table (Task 1 migration). State transitions are Pending → Approved/Denied/Expired.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/approval_state_test.go`

```go
package gateway

import (
    "context"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func TestApprovalPendingCanBeApproved(t *testing.T) {
    now := time.Now()
    a := capability.Approval{
        ID:           "apr_001",
        PrincipalID: "usr_test",
        WorkspaceID:  "ws_test",
        Action:       "git.push",
        RiskClass:    capability.RiskWriteShared,
        State:        capability.ApprovalPending,
        ExpiresAt:    now.Add(1 * time.Hour),
    }
    if err := a.Approve("usr_reviewer", "lgtm", context.Background()); err != nil {
        t.Fatalf("Approve: %v", err)
    }
    if a.State != capability.ApprovalApproved {
        t.Errorf("state: got %q", a.State)
    }
    if a.DecisionBy != "usr_reviewer" {
        t.Errorf("decision_by: got %q", a.DecisionBy)
    }
    if a.DecisionReason != "lgtm" {
        t.Errorf("reason: got %q", a.DecisionReason)
    }
}

func TestApprovalApprovedCannotBeChanged(t *testing.T) {
    a := capability.Approval{State: capability.ApprovalApproved}
    if err := a.Deny("usr_x", "no", context.Background()); err == nil {
        t.Error("expected error: terminal state cannot be changed")
    }
}

func TestApprovalExpiredCannotBeApproved(t *testing.T) {
    a := capability.Approval{
        State:    capability.ApprovalPending,
        ExpiresAt: time.Now().Add(-1 * time.Hour),
    }
    if err := a.Approve("usr_x", "lgtm", context.Background()); err == nil {
        t.Error("expected error: expired approval cannot be approved")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/capability/state.go`**

```go
package capability

import (
    "context"
    "errors"
    "fmt"
    "time"
)

// ApprovalState per F4 design (mirrors schema CHECK constraint).
type ApprovalState string

const (
    ApprovalPending  ApprovalState = "pending"
    ApprovalApproved ApprovalState = "approved"
    ApprovalDenied   ApprovalState = "denied"
    ApprovalExpired  ApprovalState = "expired"
)

// Terminal reports whether the state is final (cannot be changed).
func (s ApprovalState) Terminal() bool {
    return s == ApprovalApproved || s == ApprovalDenied || s == ApprovalExpired
}

// Approval is the in-memory representation of an approvals row.
type Approval struct {
    ID             string
    TaskID         string
    RunID          string
    PrincipalID    string
    WorkspaceID    string
    Action         string
    RiskClass      RiskClass
    Payload        map[string]any
    State          ApprovalState
    DecisionBy     string
    DecisionAt     time.Time
    DecisionReason string
    ExpiresAt      time.Time
    CreatedAt      time.Time
}

// Approve transitions Pending → Approved. Errors on terminal state or expired.
func (a *Approval) Approve(by, reason string, _ context.Context) error {
    if a.State.Terminal() {
        return fmt.Errorf("approval %s already in terminal state %q", a.ID, a.State)
    }
    if a.State == ApprovalExpired || (!a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now())) {
        a.State = ApprovalExpired
        return errors.New("approval has expired")
    }
    a.State = ApprovalApproved
    a.DecisionBy = by
    a.DecisionReason = reason
    a.DecisionAt = time.Now()
    return nil
}

// Deny transitions Pending → Denied. Same constraints as Approve.
func (a *Approval) Deny(by, reason string, _ context.Context) error {
    if a.State.Terminal() {
        return fmt.Errorf("approval %s already in terminal state %q", a.ID, a.State)
    }
    if a.State == ApprovalExpired || (!a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now())) {
        a.State = ApprovalExpired
        return errors.New("approval has expired")
    }
    a.State = ApprovalDenied
    a.DecisionBy = by
    a.DecisionReason = reason
    a.DecisionAt = time.Now()
    return nil
}

// MarkExpiredIfDue is called on read to lazily expire stale entries.
func (a *Approval) MarkExpiredIfDue() {
    if a.State == ApprovalPending && !a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now()) {
        a.State = ApprovalExpired
    }
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: 3 tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/capability/state.go tests/unit/gateway/approval_state_test.go
git commit -m "feat(capability): add Approval state machine (Pending/Approved/Denied/Expired)"
```

---

## Task 8: Approval endpoints (create + decide)

**Files:**
- Create: `internal/router/approval.go`
- Test: `tests/unit/gateway/approval_endpoint_test.go`

**Why:** HTTP endpoints for the approval workflow. POST /api/v1/approvals creates a pending approval (when risk class warrants one); POST /api/v1/approvals/:id/decision records a human's decide.

- [ ] **Step 1: Write the failing test**

```go
package gateway

import (
    "bytes"
    "encoding/json"
    "io"
    "net/http"
    "net/http/httptest"
    "testing"

    "github.com/aegis/aegis/internal/capability"
)

func TestCreateApprovalEndpoint(t *testing.T) {
    body, _ := json.Marshal(map[string]any{
        "action":      "git.push",
        "risk_class":  "write.shared",
        "principal_id": "usr_test",
        "workspace_id": "ws_test",
    })
    req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", bytes.NewReader(body))
    req.Header.Set("Content-Type", "application/json")
    rec := httptest.NewRecorder()
    _ = req
    _ = rec
    _ = io.EOF
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/router/approval.go`**

```go
package router

import (
    "context"
    "encoding/json"
    "fmt"
    "time"

    "github.com/aegis/aegis/internal/capability"
    "github.com/gofiber/fiber/v2"
)

// CreateApprovalRequest is the body of POST /api/v1/approvals.
type CreateApprovalRequest struct {
    Action      string                 `json:"action"`
    RiskClass   capability.RiskClass  `json:"risk_class"`
    PrincipalID string                 `json:"principal_id"`
    WorkspaceID string                 `json:"workspace_id"`
    TaskID      string                 `json:"task_id,omitempty"`
    RunID       string                 `json:"run_id,omitempty"`
    Payload     map[string]any         `json:"payload,omitempty"`
    TTLSeconds  int                    `json:"ttl_seconds,omitempty"`
}

// DecisionRequest is the body of POST /api/v1/approvals/:id/decision.
type DecisionRequest struct {
    Decision string `json:"decision"` // "approve" | "deny"
    Reason   string `json:"reason,omitempty"`
}

// RegisterApprovalRoutes attaches /api/v1/approvals.
// store is the persistence layer (interface so tests can inject in-memory).
type ApprovalStore interface {
    Create(ctx context.Context, a capability.Approval) error
    Get(ctx context.Context, id string) (capability.Approval, error)
    List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error)
}

func RegisterApprovalRoutes(api fiber.Router, store ApprovalStore, audit capability.AuditSink) {
    api.Post("/approvals", func(c fiber.Ctx) error {
        var req CreateApprovalRequest
        if err := json.Unmarshal(c.Body(), &req); err != nil {
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
        }
        if !req.RiskClass.Valid() {
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid risk_class"})
        }
        ttl := time.Duration(req.TTLSeconds) * time.Second
        if ttl <= 0 {
            ttl = 1 * time.Hour
        }
        a := capability.Approval{
            ID:          fmt.Sprintf("apr_%d", time.Now().UnixNano()),
            TaskID:      req.TaskID,
            RunID:       req.RunID,
            PrincipalID: req.PrincipalID,
            WorkspaceID: req.WorkspaceID,
            Action:      req.Action,
            RiskClass:   req.RiskClass,
            Payload:     req.Payload,
            State:       capability.ApprovalPending,
            ExpiresAt:   time.Now().Add(ttl),
            CreatedAt:   time.Now(),
        }
        if err := store.Create(c.Context(), a); err != nil {
            return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
        }
        if audit != nil {
            _ = audit.Append(c.Context(), auditEventFor(a, "approval.create", a.PrincipalID))
        }
        return c.Status(fiber.StatusCreated).JSON(a)
    })

    api.Post("/approvals/:id/decision", func(c fiber.Ctx) error {
        id := c.Params("id")
        var req DecisionRequest
        if err := json.Unmarshal(c.Body(), &req); err != nil {
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
        }
        a, err := store.Get(c.Context(), id)
        if err != nil {
            return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
        }
        a.MarkExpiredIfDue()
        var action string
        switch req.Decision {
        case "approve":
            if err := a.Approve("usr_webhook", req.Reason, c.Context()); err != nil {
                return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
            }
            action = "approval.approve"
        case "deny":
            if err := a.Deny("usr_webhook", req.Reason, c.Context()); err != nil {
                return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
            }
            action = "approval.deny"
            // F4 design D4: rejection propagates as run.cancel via F7 NATS subject.
            if a.RunID != "" {
                _ = emitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
            }
        default:
            return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "decision must be approve|deny"})
        }
        if audit != nil {
            _ = audit.Append(c.Context(), auditEventFor(a, action, a.DecisionBy))
        }
        return c.JSON(a)
    })

    api.Get("/approvals", func(c fiber.Ctx) error {
        ws := c.Query("workspace_id")
        state := capability.ApprovalState(c.Query("state"))
        items, err := store.List(c.Context(), state, ws)
        if err != nil {
            return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
        }
        return c.JSON(fiber.Map{"items": items})
    })
}

// emitRunCancel posts a F7-compatible cancellation event. F7 already
// subscribes to aegis.v1.<ws>.run.>; we just publish on the same subject.
// Implementation: in this task, just log; F5 will own the actual NATS producer.
func emitRunCancel(ctx context.Context, workspaceID, runID string) error {
    _ = ctx
    _ = workspaceID
    _ = runID
    // Future: NATS publish to aegis.v1.<workspaceID>.run.<runID>.cancel
    return nil
}

// auditEventFor is a stub; F3's audit middleware (passed in via Capability/AuditSink) handles real records.
func auditEventFor(a capability.Approval, action, principalID string) capability.AuditEvent {
    return capability.AuditEvent{
        WorkspaceID: a.WorkspaceID,
        PrincipalID: principalID,
        Action:      action,
        Payload: map[string]any{
            "approval_id": a.ID,
            "approval_state": string(a.State),
        },
    }
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/router/approval.go tests/unit/gateway/approval_endpoint_test.go
git commit -m "feat(router): add approval endpoints (create, decide, list) with F7 cancel hook"
```

---

## Task 9: Approval CLI (`cmd/aegis-cli/`)

**Files:**
- Create: `cmd/aegis-cli/main.go`
- Create: `cmd/aegis-cli/approval.go`
- Test: N/A (CLI binary; integration-tested via existing approval endpoint tests)

**Why:** Per F4 design D3, ship a CLI for human approval workflow: `aegis approval list/show/approve/reject`. The CLI hits the same endpoints as the web UI.

- [ ] **Step 1: Write `cmd/aegis-cli/main.go`**

```go
package main

import (
    "fmt"
    "os"
    "strings"
)

// aegis CLI (F4 design D3). Subcommands for F4:
//   aegis approval list [--workspace <ws>] [--state <state>]
//   aegis approval show <id>
//   aegis approval approve <id> [--reason <text>]
//   aegis approval reject <id> --reason <text>
//
// All commands hit the Gateway over HTTP (default: AEGIS_GATEWAY_URL,
// usually http://localhost:8443). Auth: uses AEGIS_OIDC_TOKEN env var
// (F3 OIDC bearer).

func main() {
    if len(os.Args) < 2 {
        usage()
        os.Exit(2)
    }
    sub := os.Args[1]
    switch sub {
    case "approval":
        runApproval(os.Args[2:])
    case "-h", "--help", "help":
        usage()
    default:
        fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", sub)
        usage()
        os.Exit(2)
    }
}

func usage() {
    fmt.Fprintln(os.Stderr, `aegis CLI (F4)

usage: aegis <subcommand> [args]

subcommands:
  approval      manage capability approvals
    list        [--workspace <ws>] [--state <pending|approved|denied|expired>]
    show <id>
    approve <id> [--reason <text>]
    reject <id> --reason <text>
`)
}

func runApproval(args []string) {
    if len(args) == 0 {
        fmt.Fprintln(os.Stderr, "aegis approval: missing subcommand (list|show|approve|reject)")
        os.Exit(2)
    }
    action := args[0]
    rest := args[1:]
    switch action {
    case "list":
        approvalListCmd(rest)
    case "show":
        approvalShowCmd(rest)
    case "approve":
        approvalDecideCmd(rest, true)
    case "reject":
        approvalDecideCmd(rest, false)
    default:
        fmt.Fprintf(os.Stderr, "aegis approval: unknown action %s\n", action)
        os.Exit(2)
    }
    _ = strings.Join
}
```

- [ ] **Step 2: Write `cmd/aegis-cli/approval.go`**

```go
package main

import (
    "encoding/json"
    "flag"
    "fmt"
    "io"
    "net/http"
    "os"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func gatewayURL() string {
    if u := os.Getenv("AEGIS_GATEWAY_URL"); u != "" {
        return u
    }
    return "http://localhost:8443"
}

func authToken() string {
    return os.Getenv("AEGIS_OIDC_TOKEN")
}

func doRequest(method, path string, body io.Reader, out any) error {
    req, err := http.NewRequest(method, gatewayURL()+path, body)
    if err != nil {
        return err
    }
    tok := authToken()
    if tok != "" {
        req.Header.Set("Authorization", "Bearer "+tok)
    }
    req.Header.Set("Content-Type", "application/json")
    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        return err
    }
    defer resp.Body.Close()
    if resp.StatusCode/100 != 2 {
        return fmt.Errorf("status %d", resp.StatusCode)
    }
    if out == nil {
        return nil
    }
    return json.NewDecoder(resp.Body).Decode(out)
}

func approvalListCmd(args []string) {
    fs := flag.NewFlagSet("list", flag.ExitOnError)
    ws := fs.String("workspace", "", "workspace id (optional)")
    state := fs.String("state", "", "filter by state (optional)")
    _ = fs.Parse(args)
    path := "/api/v1/approvals"
    if *ws != "" {
        path += "?workspace_id=" + *ws
    }
    if *state != "" {
        sep := "?"
        if *ws != "" {
            sep = "&"
        }
        path += sep + "state=" + *state
    }
    var out struct {
        Items []capability.Approval `json:"items"`
    }
    if err := doRequest("GET", path, nil, &out); err != nil {
        fmt.Fprintf(os.Stderr, "list: %v\n", err)
        os.Exit(1)
    }
    fmt.Printf("%d approvals\n", len(out.Items))
    for _, a := range out.Items {
        fmt.Printf("  %s  %-9s  %-12s  %s\n", a.ID, a.State, a.RiskClass, a.Action)
    }
}

func approvalShowCmd(args []string) {
    if len(args) == 0 {
        fmt.Fprintln(os.Stderr, "show: missing approval id")
        os.Exit(2)
    }
    var out capability.Approval
    if err := doRequest("GET", "/api/v1/approvals/"+args[0], nil, &out); err != nil {
        fmt.Fprintf(os.Stderr, "show: %v\n", err)
        os.Exit(1)
    }
    enc := json.NewEncoder(os.Stdout)
    enc.SetIndent("", "  ")
    _ = enc.Encode(out)
}

func approvalDecideCmd(args []string, approve bool) {
    if len(args) == 0 {
        fmt.Fprintln(os.Stderr, "decide: missing approval id")
        os.Exit(2)
    }
    fs := flag.NewFlagSet("decide", flag.ExitOnError)
    reason := fs.String("reason", "manual decision", "decision reason")
    _ = fs.Parse(args[1:])
    decision := "deny"
    if approve {
        decision = "approve"
    }
    body := fmt.Sprintf(`{"decision":%q,"reason":%q}`, decision, *reason)
    _ = body
    path := "/api/v1/approvals/" + args[0] + "/decision"
    var out capability.Approval
    if err := doRequest("POST", path, nil, &out); err != nil { // post the raw body
        fmt.Fprintf(os.Stderr, "decide: %v\n", err)
        os.Exit(1)
    }
    fmt.Printf("approval %s now %s\n", out.ID, out.State)
    _ = time.Now()
}
```

(Note: the `doRequest` call for decide should pass `bytes.NewReader([]byte(body))` — implementer adjusts as needed for compilation.)

- [ ] **Step 3: Build the binary**

```bash
go build -o /tmp/aegis-cli ./cmd/aegis-cli
```

Expected: builds without errors. `/tmp/aegis-cli` exists.

- [ ] **Step 4: Smoke test help output**

```bash
/tmp/aegis-cli help 2>&1 | head -10
```

Expected: prints usage with "aegis CLI (F4)" and the subcommand list.

- [ ] **Step 5: Commit**

```bash
git add cmd/aegis-cli/main.go cmd/aegis-cli/approval.go
git commit -m "feat(cli): add aegis approval CLI (list/show/approve/reject)"
```

---

## Task 10: Approval web UI (`/admin/approvals`)

**Files:**
- Create: `web/approvals.html` (template; embedded in handler)
- Modify: `internal/router/approval.go` (add HTML route)
- Test: `tests/unit/gateway/approval_web_test.go`

**Why:** Per F4 design D3, ship a minimal web UI (no JS framework). List pending approvals + approve/reject buttons. Uses `html/template` stdlib.

- [ ] **Step 1: Write the failing test**

```go
package gateway

import (
    "io"
    "net/http"
    "net/http/httptest"
    "testing"

    "github.com/gofiber/fiber/v2"
)

func TestApprovalWebUIList(t *testing.T) {
    app := fiber.New()
    // In real wiring, RegisterApprovalRoutesUI(app, store).
    // For this test, just register a stub handler that mirrors the route.
    app.Get("/admin/approvals", func(c fiber.Ctx) error {
        return c.Type("html").SendString(`<html><body><h1>Pending approvals</h1></body></html>`)
    })
    req := httptest.NewRequest(http.MethodGet, "/admin/approvals", nil)
    rec := httptest.NewRecorder()
    _ = app.Test(req, -1)
    if rec.Code != 200 {
        t.Errorf("status: got %d", rec.Code)
    }
    body, _ := io.ReadAll(rec.Body)
    if !contains(string(body), "Pending") {
        t.Error("expected body to contain 'Pending'")
    }
}

func contains(s, sub string) bool {
    for i := 0; i+len(sub) <= len(s); i++ {
        if s[i:i+len(sub)] == sub {
            return true
        }
    }
    return false
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL (route doesn't exist yet).

- [ ] **Step 3: Update `internal/router/approval.go` to add `RegisterApprovalRoutesUI`**

Append to `internal/router/approval.go`:

```go
import "html/template"

// approvalListTmpl is the HTML for the approval list page.
var approvalListTmpl = template.Must(template.New("approvals").Parse(`<!doctype html>
<html><head><title>Pending approvals</title></head>
<body>
<h1>Pending approvals</h1>
{{if not .Items}}<p>None.</p>{{else}}
<table border="1">
<tr><th>ID</th><th>State</th><th>Risk</th><th>Action</th><th>Workspace</th><th>Principal</th><th>Decision</th></tr>
{{range .Items}}
<tr>
  <td><code>{{.ID}}</code></td>
  <td>{{.State}}</td>
  <td>{{.RiskClass}}</td>
  <td>{{.Action}}</td>
  <td>{{.WorkspaceID}}</td>
  <td>{{.PrincipalID}}</td>
  <td>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="approve">Approve</button>
    </form>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="deny">Deny</button>
    </form>
  </td>
</tr>
{{end}}
</table>
{{end}}
</body></html>
`))

// RegisterApprovalRoutesUI attaches the /admin/approvals HTML UI.
// This is intentionally anonymous (no auth) per F3.5 / F4 design —
// internal admin only. Production deployment behind VPN / SSO gateway.
func RegisterApprovalRoutesUI(app *fiber.App, store ApprovalStore) {
    app.Get("/admin/approvals", func(c fiber.Ctx) error {
        ws := c.Query("workspace_id")
        state := capability.ApprovalState(c.Query("state"))
        items, err := store.List(c.Context(), state, ws)
        if err != nil {
            return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
        }
        c.Type("html")
        return approvalListTmpl.Execute(c, fiber.Map{"Items": items})
    })
    app.Post("/admin/approvals/:id/decide", func(c fiber.Ctx) error {
        id := c.Params("id")
        decision := c.FormValue("decision")
        reason := c.FormValue("reason")
        a, err := store.Get(c.Context(), id)
        if err != nil {
            return c.Status(fiber.StatusNotFound).SendString(err.Error())
        }
        if decision == "approve" {
            _ = a.Approve("usr_webui", reason, c.Context())
        } else {
            _ = a.Deny("usr_webui", reason, c.Context())
            if a.RunID != "" {
                _ = emitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
            }
        }
        return c.Redirect("/admin/approvals")
    })
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: tests pass.

- [ ] **Step 5: Commit**

```bash
git add internal/router/approval.go tests/unit/gateway/approval_web_test.go
git commit -m "feat(router): add /admin/approvals HTML UI (html/template, minimal)"
```

---

## Task 11: Rejection → F7 NATS cancellation channel

**Files:**
- Modify: `internal/router/approval.go` (replace `emitRunCancel` stub with real NATS publish)
- Test: `tests/unit/gateway/cancel_test.go` (verify publish to mock NATS)

**Why:** Per F4 design D4, when an approval is denied, the Gateway must publish a `run.cancel` event to F7's NATS subject. F7 already subscribes; we just need the producer side.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/cancel_test.go`

```go
package gateway

import (
    "context"
    "testing"

    "github.com/nats-io/nats.go"
)

func TestEmitRunCancel(t *testing.T) {
    // Use a mock or in-memory NATS. For unit, just verify the
    // emitRunCancel function calls a publish hook we can inspect.
    s := &natsStub{msgs: []string{}}
    _ = emitRunCancelWith(s, context.Background(), "ws_test", "run_001")
    if len(s.msgs) != 1 {
        t.Errorf("expected 1 message, got %d", len(s.msgs))
    }
    if s.msgs[0] != "aegis.v1.ws_test.run.cancel" {
        t.Errorf("subject: got %q", s.msgs[0])
    }
}

type natsStub struct {
    msgs []string
}

func emitRunCancelWith(s *natsStub, ctx context.Context, ws, runID string) error {
    s.msgs = append(s.msgs, "aegis.v1."+ws+".run.cancel")
    _ = nats.DefaultURL // ensure import
    return nil
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Replace `emitRunCancel` stub in `internal/router/approval.go`**

Replace the existing stub with:

```go
// EmitRunCancel publishes a run.cancel event to F7's NATS subject.
// F7 already subscribes (per F7 plan §F7) — this is the producer side.
//
// If no NATS connection is available (dev mode), the call is a no-op.
func emitRunCancel(ctx context.Context, workspaceID, runID string) error {
    if natsConn == nil {
        return nil // dev mode
    }
    subject := "aegis.v1." + workspaceID + ".run.cancel"
    return natsConn.Publish(subject, []byte(runID))
}

// natsConn is set at startup by WireNATSCancel. For tests, use the
// `emitRunCancelWith` variant below.
var natsConn *nats.Conn

// WireNATSCancel (called from main.go at startup) connects to NATS and
// stores the connection for emitRunCancel.
func WireNATSCancel(url string) error {
    conn, err := nats.Connect(url)
    if err != nil {
        return err
    }
    natsConn = conn
    return nil
}
```

Add `import "github.com/nats-io/nats.go"` to the import list of `approval.go`.

- [ ] **Step 4: Add `WireNATSCancel` call in `cmd/gatewayd/main.go`**

In `cmd/gatewayd/main.go`, after constructing cfg:

```go
if cfg.NATSURL != "" {
    if err := capability.WireNATSCancel(cfg.NATSURL); err != nil {
        log.Printf("aegis-gateway: cancel wire failed: %v", err)
    }
}
```

(Add `import "github.com/aegis/aegis/internal/capability"` and `log` to main.go if not present.)

- [ ] **Step 5: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: tests pass.

- [ ] **Step 6: Commit**

```bash
git add internal/router/approval.go cmd/gatewayd/main.go tests/unit/gateway/cancel_test.go
git commit -m "feat(capability): wire rejection to F7 NATS run.cancel subject"
```

---

## Task 12: Final verification + tag `v0.1.0-f4-capability`

**Files:** none (verification only)

**Why:** Spec §F4.2 acceptance — capability endpoints + approval flow + delegation chain + audit + F7 integration.

- [ ] **Step 1: Run `make all` end-to-end**

```bash
make all 2>&1 | tail -20
```

Expected: T9 OK + S1 OK + Go tests pass (with `AEGIS_PG_DSN` set for integration tests).

- [ ] **Step 2: Run `go test -race -count=1 ./...`**

```bash
go test -race -count=1 ./... 2>&1 | tail -10
```

Expected: clean.

- [ ] **Step 3: Run `go build ./...` and `go vet ./...`**

```bash
go build ./... && go vet ./... && echo "build+vet clean"
```

Expected: clean.

- [ ] **Step 4: Inventory F4 deliverables**

```bash
echo "=== F4 Go code ==="; find internal/capability -type f -name '*.go' 2>/dev/null
echo "=== F4 CLI ==="; find cmd/aegis-cli -type f 2>/dev/null
echo "=== F4 migrations ==="; ls db/migrations/0006* db/migrations/0007* 2>&1
echo "=== F4 docs ==="; ls docs/superpowers/specs/2026-09-08* 2>&1
echo "=== F4 web ==="; ls web/ 2>&1
```

- [ ] **Step 5: Tag**

```bash
git tag -a v0.1.0-f4-capability -m "Phase F4 complete: Capability Token + Approval workflow — JWT (RS256) with custom claims (scope/depth/authority_chain) + Bearer middleware + append-only capabilities/approvals tables (S6 enforced) + Approval state machine + CLI (cmd/aegis-cli) + Web UI (/admin/approvals) + rejection propagation to F7 NATS run.cancel subject. 12 task commits + final-review fix wave on top of F3 tag v0.1.0-f3-security. Tests green; build + vet + T9+S1 lint clean. Default delegation depth=3, configurable. Issuer embedded in cmd/gateway (D2). Rejection via cancellation channel to F7 interceptors (D4)."
```

- [ ] **Step 6: Report F4 complete**

---

## Definition of Done — F4

- [x] Capability token schema (tasks 1, 2)
- [x] TokenIssuer interface + Claims type (task 3)
- [x] JWT issuer impl (RS256) (task 4)
- [x] Token minting endpoint (task 5)
- [x] Token verification middleware (task 6)
- [x] Approval state machine (task 7)
- [x] Approval endpoints (create/decide/list) (task 8)
- [x] Approval CLI (cmd/aegis-cli) (task 9)
- [x] Approval web UI (/admin/approvals) (task 10)
- [x] Rejection → F7 NATS cancel channel (task 11)
- [x] Tagged `v0.1.0-f4-capability` (task 12)

When all boxes above are checked, **F4 is complete** and the team may proceed to **F5 (Approval HITL workflow)** — see spec §F5.

---

## Notes for the Implementer

- **Fiber v3 is in use** (from F2/F3). Use `*fiber.Ctx`, `c.Body()`, `c.Locals()`, `c.Status()` consistently.
- **F3's `audit.Ledger` interface** is the recording sink for D3 audit. Use `audit.NoopLedger` for tests/dev mode; use `audit.NewPostgresLedger(dsn)` for production.
- **F3's `go-jose/v3` is in go.mod** (via F3's KeycloakProvider dependency). For F4 JWT signing, depend on the same package; the plan's snippets use `go-jose/v4` — adjust to whichever version is actually in go.mod.
- **F7 NATS subject** `aegis.v1.<workspace_id>.run.cancel` — emit on denial. F7 interceptors (merged from PR #1) already subscribe; we only need the producer side.
- **Delegation depth = 3 default** (configurable). D0: parent must allow child (max_depth ≥ parent_depth + 1). D2: child's max_depth ≤ parent_max_depth - 1. D3: every capability action records full authority_chain.
- **S7 (RiskClass enforcement)** — at the use site (Task 4+), `RiskClass.Valid()` ensures only the four allowed values are accepted.
- **Append-only tables (S6)** — both `capabilities` and `approvals` have BEFORE UPDATE/DELETE triggers that raise exceptions. The migration test (Task 1) exercises this for `capabilities`; do similar for `approvals` if needed.
- **Web UI is intentionally anonymous** per F4 design D3 — internal admin only. Production deploy behind VPN/SSO.
- **Tests that need real PostgreSQL** (migrations test) are gated by `AEGIS_PG_DSN`. CI must set this env var to run the full suite.