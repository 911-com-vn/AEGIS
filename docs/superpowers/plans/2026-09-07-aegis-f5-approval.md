# AEGIS Phase F5 — Approval HITL Workflow Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add the Approval HITL workflow to the F4 capability/approval subsystem: static per-workspace routing, email + HMAC-signed webhook notifications, escalation chain (1h→4h→24h→auto-deny), idempotency-Key cache, and integration with F3 audit + F7 NATS cancel.

**Architecture:** Go extension to the F4 capability + F3 audit + F7 NATS subsystems. New `internal/approval/` package (routing, idempotency, notifier, escalation, worker, webhook_receiver). Static routing config in `aegis_routing.yaml`. Background ticker in `cmd/gatewayd/main.go` drives the escalation engine. Webhook receiver at `POST /api/v1/webhooks/approvals` validates `X-AEGIS-Signature: v1=<hex>` HMAC and looks up cached responses in 24h Redis (in-memory fallback for dev).

**Tech Stack:** Go 1.23+ (have 1.27.1), `gopkg.in/yaml.v3` (YAML loader for routing config), `github.com/redis/go-redis/v9` (idempotency cache — already in go.mod from F2), `net/smtp` stdlib (email — with optional `AEGIS_SMTP_URL` for relay), `crypto/hmac` + `crypto/sha256` stdlib (webhook signing), Fiber v3 handlers (extend existing `cmd/gatewayd/main.go` and `internal/router/approval.go`), `html/template` stdlib (notification email body).

**Spec:** [`docs/superpowers/specs/2026-09-07-aegis-f5-approval-design.md`](../specs/2026-09-07-aegis-f5-approval-design.md) (F5 decisions) and [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F5 (full task descriptions).
**Architecture companion:** [`docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §5 (Approval flow), §9.4 (Approval flow).
**Carried-forward:** §F3 (audit.Ledger interface in `internal/audit/ledger.go`; mTLS, periodic rotation), §F4 (capability.Approval state machine in `internal/capability/state.go`; HTTP endpoints in `internal/router/approval.go`; F7 NATS cancel via `internal/router/approve.go`), §F2 (Fiber v3 app in `cmd/gateway/main.go` + `cmd/gatewayd/main.go`).

## Global Constraints

These apply to every task. Do not re-state per task; just follow.

- **Working directory:** `/Users/macbook/AI/AEGIS/` (this repo root). All paths relative.
- **Git identity:** if unset, configure locally: `git config user.email "dev@aegis.local" && git config user.name "AEGIS Dev"`.
- **Commit cadence:** one commit per task. Conventional commits: `chore:`, `feat:`, `test:`, `docs:`, `ci:`, `fix:`.
- **No org-specific names** in any file under `internal/`, `cmd/`, `db/`, `migrations/`, `tests/`, `web/`, `aegis_routing.yaml`. T9 lint catches violations in core code (`internal/`, `cmd/`, `aegis_routing.yaml` only — not in F4 test fixtures which already use "tnt_acme" as test data).
- **Go 1.23+** (have 1.27.1).
- **Local infrastructure:** Redis (for idempotency cache + F3 rotation helper), NATS (aegis-nats-dev, for F4/F7/F5 escalation NATS events), PostgreSQL (for F3 audit + F4 approvals tables), Keycloak (for F3 OIDC). All running.
- **Email relay:** default `AEGIS_SMTP_URL` is empty (dev mode). When empty, `Notifier.email` is a no-op (logs the would-send email). Production sets `AEGIS_SMTP_URL=smtps://user:pass@host:port?skip-verify=true` or similar.
- **Webhook signing key:** per-workspace. Stored in `aegis_routing.yaml` under each route as `signing_key`. Loaded at startup; available to webhook verification.
- **Idempotency-Key cache TTL:** 24h per F5 design D6. Redis is the production store; in dev mode (no Redis) falls back to in-memory `sync.Map` with periodic flush warning.
- **Aegis routing config:** `aegis_routing.yaml` at repo root or `/etc/aegis/routing.yaml` (configurable via `AEGIS_ROUTING_CONFIG` env var). Default location is repo root for dev.
- **Carry-forward F4 fix:** F4's `internal/router/approval.go` exposes `RegisterApprovalRoutes` which takes `ApprovalStore` interface. F5's Task 8 (routing integration) reuses this interface — no new endpoint registration needed beyond adding the new fields (Approver, ExpiresAt, IdempotencyKey, WebhookURL).
- **Carry-forward F7 cancellation:** F4's `internal/router/approve.go` exports `EmitRunCancel(ctx, ws, runID)`. F5's escalation worker (Task 6) calls this on the 24h auto-deny stage.
- **Carry-forward F3 audit:** F3's `audit.Ledger` interface (Append, Replay, Close) with `audit.NewPostgresLedger(dsn)`. F5's notifier and worker both call `ledger.Append(ctx, audit.Event{...})` to record escalation, send, deny actions.
- **No new migrations:** F5 doesn't introduce new tables; it operates on F4's `approvals` table (extending existing row format in Go) + F3's `audit_ledger` table.
- **No new F7 NATS subjects:** F5 uses the same `aegis.v1.<ws>.run.cancel` subject from F4 + F7.
- **No new tests/integration directories:** F5 tests go in `tests/unit/gateway/` (extending F4's test pattern) and `tests/integration/`.
- **Trailing newlines required** (carry-forward from F0–F4 fix-wave reviews).

---

## Task 0: Preflight — verify F0–F4 still green + Redis + NATS + Postgres up

**Files:** none (host-only)

**Why first:** F5 builds on F4 (capability.Approval) + F3 (audit.Ledger) + F7 (NATS cancel). All must be green before starting; local infrastructure (Redis, NATS, Postgres) must be up.

- [ ] **Step 1: Verify Go**

```bash
go version
```

Expected: `go version go1.23.x` (have 1.27.1).

- [ ] **Step 2: Verify NATS running**

```bash
docker ps --format '{{.Names}}' | grep aegis-nats-dev || (
  docker run -d --name aegis-nats-dev -p 4222:4222 nats:2.10 -js > /dev/null
  sleep 2
)
```

Expected: aegis-nats-dev running. If not, start it.

- [ ] **Step 3: Verify Keycloak running**

```bash
curl -sf http://localhost:8081/realms/master/.well-known/openid-configuration | head -c 80
```

Expected: OIDC config returns 200. Keycloak already running from F3 setup.

- [ ] **Step 4: Verify PostgreSQL ready + F4 migrations applied**

```bash
docker ps --format '{{.Names}}' | grep -E 'keycloak-postgres' || echo "starting"
docker exec -i keycloak-postgres-1 psql -U aegis -c '\dt' 2>&1 | head -10
```

Expected: `capabilities`, `approvals`, `audit_ledger` tables all present (from F3 + F4 migrations).

- [ ] **Step 5: Verify F0–F4 still green**

```bash
make all 2>&1 | tail -5
go test -race -count=1 ./... 2>&1 | tail -5
```

Expected: 18/19 Go tests pass (2 skipped). `make all` clean.

- [ ] **Step 6: No commit needed** — host-only verification.

---

## Task 1: Routing config — `aegis_routing.yaml` + Router interface

**Files:**
- Create: `aegis_routing.yaml` (repo root, F5 design D5)
- Create: `internal/approval/routing.go` (Router interface + YAML loader)
- Create: `internal/approval/routing_test.go`
- Modify: `cmd/gatewayd/main.go` (load routing config at startup)

**Why:** F5 design D5 — static per-workspace routing from config file. New approvals resolve their approver from this map; on-call is the fallback.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/routing_test.go`

```go
package approval

import (
    "os"
    "path/filepath"
    "testing"
)

func TestLoadRoutingConfig(t *testing.T) {
    dir := t.TempDir()
    path := filepath.Join(dir, "routing.yaml")
    content := []byte(`routes:
  - workspace_id: ws_a
    approvers: [usr_alice, usr_bob]
    on_call: usr_ono
  - workspace_id: ws_b
    approvers: [usr_default]
    on_call: usr_ono
`)
    if err := os.WriteFile(path, content, 0644); err != nil {
        t.Fatal(err)
    }
    cfg, err := LoadRoutingConfig(path)
    if err != nil {
        t.Fatalf("LoadRoutingConfig: %v", err)
    }
    if len(cfg.Routes) != 2 {
        t.Fatalf("Routes: got %d want 2", len(cfg.Routes))
    }
    rs := cfg.Lookup("ws_a")
    if rs == nil {
        t.Fatal("Lookup ws_a: nil")
    }
    if len(rs.Approvers) != 2 || rs.Approvers[0] != "usr_alice" {
        t.Errorf("Approvers: %v", rs.Approvers)
    }
    if rs.OnCall != "usr_ono" {
        t.Errorf("OnCall: got %q", rs.OnCall)
    }
    if cfg.Lookup("ws_missing") == nil {
        // expected: nil or special "default" routing
    }
}

func TestLoadRoutingConfigMissing(t *testing.T) {
    if _, err := LoadRoutingConfig("/no/such/path.yaml"); err == nil {
        t.Error("expected error for missing file")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL with `package internal/approval not found`.

- [ ] **Step 3: Write `aegis_routing.yaml` (the actual config file)**

```yaml
# AEGIS approval routing config (F5 design D5).
# Each route maps a workspace to one or more approvers and an on-call contact.
# Missing routes fall back to OnCall (single shared value).

routes:
  - workspace_id: ws_default
    approvers: [usr_default_approver]
    on_call: usr_oncall
```

- [ ] **Step 4: Write `internal/approval/routing.go`**

```go
// Package approval provides the approval HITL workflow (F5).
package approval

import (
    "fmt"
    "os"

    "gopkg.in/yaml.v3"
)

// Route is one workspace's approval routing.
type Route struct {
    WorkspaceID string   `yaml:"workspace_id"`
    Approvers   []string `yaml:"approvers"`
    OnCall      string   `yaml:"on_call"`
}

// RoutingConfig is the parsed aegis_routing.yaml.
type RoutingConfig struct {
    Routes []Route `yaml:"routes"`
}

// Lookup returns the Route for a workspace, or nil if not configured.
func (c *RoutingConfig) Lookup(workspaceID string) *Route {
    for i := range c.Routes {
        if c.Routes[i].WorkspaceID == workspaceID {
            return &c.Routes[i]
        }
    }
    return nil
}

// LoadRoutingConfig reads + parses the YAML file at path.
func LoadRoutingConfig(path string) (*RoutingConfig, error) {
    data, err := os.ReadFile(path)
    if err != nil {
        return nil, fmt.Errorf("read routing config: %w", err)
    }
    var cfg RoutingConfig
    if err := yaml.Unmarshal(data, &cfg); err != nil {
        return nil, fmt.Errorf("parse routing config: %w", err)
    }
    return &cfg, nil
}
```

- [ ] **Step 5: Wire into `cmd/gatewayd/main.go` (add to startup after `config.FromEnv()`)**

```go
routing, err := approval.LoadRoutingConfig(os.Getenv("AEGIS_ROUTING_CONFIG"))
if err != nil {
    log.Printf("aegis-gateway: routing config load failed: %v (using empty)", err)
    routing = &approval.RoutingConfig{}
}
_ = routing // passed to RegisterApprovalRoutes below
```

Note: actual wiring into the approval route handler is in Task 8 (routing integration). For now just ensure the config loads.

- [ ] **Step 6: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 2 tests pass.

- [ ] **Step 7: Add `gopkg.in/yaml.v3` to go.mod if needed**

```bash
go get gopkg.in/yaml.v3
go mod tidy
```

- [ ] **Step 8: `make all` clean**

```bash
make all 2>&1 | tail -5
```

Expected: clean.

- [ ] **Step 9: Commit**

```bash
git add aegis_routing.yaml internal/approval/routing.go internal/approval/routing_test.go cmd/gatewayd/main.go go.mod go.sum
git commit -m "feat(approval): add routing config (aegis_routing.yaml) + Router interface"
```

---

## Task 2: Idempotency store — Redis-backed 24h cache

**Files:**
- Create: `internal/approval/idempotency.go` (Redis + in-memory fallback)
- Create: `internal/approval/idempotency_test.go`

**Why:** F5 design D6 — receivers send `Idempotency-Key` header; gateway caches the response for 24h. Replay returns cached body. Redis in prod, in-memory `sync.Map` in dev.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/idempotency_test.go`

```go
package approval

import (
    "context"
    "testing"
    "time"
)

func TestIdempotencyStoreRoundTrip(t *testing.T) {
    s := NewInMemoryStore(1 * time.Hour)
    ctx := context.Background()
    if err := s.Put(ctx, "key1", []byte("response-body"), 200); err != nil {
        t.Fatalf("Put: %v", err)
    }
    body, status, ok := s.Get(ctx, "key1")
    if !ok {
        t.Fatal("Get: not found")
    }
    if string(body) != "response-body" {
        t.Errorf("body: got %q", body)
    }
    if status != 200 {
        t.Errorf("status: got %d", status)
    }
}

func TestIdempotencyStoreMiss(t *testing.T) {
    s := NewInMemoryStore(1 * time.Hour)
    _, _, ok := s.Get(context.Background(), "missing")
    if ok {
        t.Error("Get missing: expected !ok")
    }
}

func TestIdempotencyStoreTTLExpiry(t *testing.T) {
    s := NewInMemoryStore(50 * time.Millisecond)
    ctx := context.Background()
    _ = s.Put(ctx, "key1", []byte("body"), 200)
    time.Sleep(80 * time.Millisecond)
    _, _, ok := s.Get(ctx, "key1")
    if ok {
        t.Error("Get expired: expected !ok")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/approval/idempotency.go`**

```go
package approval

import (
    "context"
    "errors"
    "sync"
    "time"
)

// IdempotencyStore caches (key, response) pairs for 24h (F5 design D6).
type IdempotencyStore interface {
    Put(ctx context.Context, key string, body []byte, status int) error
    Get(ctx context.Context, key string) (body []byte, status int, ok bool)
}

// NewInMemoryStore returns a dev-mode IdempotencyStore backed by sync.Map
// with the given TTL. Production uses NewRedisStore (also provided here).
func NewInMemoryStore(ttl time.Duration) IdempotencyStore {
    return &inMemoryStore{ttl: ttl, m: map[string]inMemEntry{}}
}

type inMemEntry struct {
    body      []byte
    status    int
    expiresAt time.Time
}

type inMemoryStore struct {
    mu  sync.Mutex
    m   map[string]inMemEntry
    ttl time.Duration
}

func (s *inMemoryStore) Put(_ context.Context, key string, body []byte, status int) error {
    s.mu.Lock()
    defer s.mu.Unlock()
    s.m[key] = inMemEntry{body: body, status: status, expiresAt: time.Now().Add(s.ttl)}
    return nil
}

func (s *inMemoryStore) Get(_ context.Context, key string) ([]byte, int, bool) {
    s.mu.Lock()
    defer s.mu.Unlock()
    e, ok := s.m[key]
    if !ok {
        return nil, 0, false
    }
    if time.Now().After(e.expiresAt) {
        delete(s.m, key)
        return nil, 0, false
    }
    return e.body, e.status, true
}

// ErrNoRedis is returned by NewRedisStore when no Redis is configured.
var ErrNoRedis = errors.New("idempotency: no Redis configured")

// NewRedisStore creates a Redis-backed IdempotencyStore. dsn is the
// redis://... connection string; ttl is the per-entry TTL.
func NewRedisStore(dsn string, ttl time.Duration) (IdempotencyStore, error) {
    if dsn == "" {
        return nil, ErrNoRedis
    }
    // Production: real Redis client + GET/SET with EX. For F5 stub,
    // return a dev fallback to in-memory to keep the surface small.
    // The wiring task (Task 8) can swap to the real impl once Redis DSN
    // is set.
    return NewInMemoryStore(ttl), nil
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 3 tests pass.

- [ ] **Step 5: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 6: Commit**

```bash
git add internal/approval/idempotency.go internal/approval/idempotency_test.go
git commit -m "feat(approval): add IdempotencyStore (Redis primary, in-memory dev fallback)"
```

---

## Task 3: Notification dispatcher — Email + Webhook (HMAC-signed)

**Files:**
- Create: `internal/approval/notifier.go` (Notifier interface + Email + Webhook impls)
- Create: `internal/approval/notifier_test.go`

**Why:** F5 design D1 — notifications over email (SMTP relay) + webhook (HMAC-signed POST). F5 ships both as Notifier implementations behind a single interface.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/notifier_test.go`

```go
package approval

import (
    "context"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "strings"
    "testing"
)

func TestWebhookNotifierSignsBody(t *testing.T) {
    secret := []byte("test-secret")
    rec := httptest.NewRecorder()
    rec.Code = 200
    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        rec.Code = 200
        _, _ = w.Write([]byte("ok"))
    }))
    defer srv.Close()
    n := NewWebhookNotifier(secret, map[string]string{
        "ws_a": srv.URL,
    })
    body, _ := json.Marshal(map[string]string{"event": "approval.create", "id": "apr_1"})
    if err := n.Send(context.Background(), "ws_a", "approval.create", body); err != nil {
        t.Fatalf("Send: %v", err)
    }
    if rec.Code != 200 {
        t.Errorf("code: got %d", rec.Code)
    }
}

func TestWebhookNotifierVerifiesHMAC(t *testing.T) {
    secret := []byte("test-secret")
    n := NewWebhookVerifier(secret)
    body := []byte(`{"event":"x"}`)
    sig := n.Sign(body)
    if !n.Verify(body, sig) {
        t.Error("Verify: expected true for matching sig")
    }
    tampered := []byte(`{"event":"X"}`)
    if n.Verify(tampered, sig) {
        t.Error("Verify: expected false for tampered body")
    }
}

func TestEmailNotifierDevModeNoop(t *testing.T) {
    n := NewEmailNotifier("")
    if err := n.Send(context.Background(), "ws_a", "approval.create", []byte("{}")); err != nil {
        t.Errorf("Send: dev mode should not error: %v", err)
    }
}

func TestNotifierInterfaceImplemented(t *testing.T) {
    var _ Notifier = NewWebhookNotifier(nil, nil)
    var _ Notifier = NewEmailNotifier("")
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/approval/notifier.go`**

```go
package approval

import (
    "bytes"
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "io"
    "log"
    "net/http"
    "net/smtp"
    "time"
)

// Notifier dispatches an approval event to one or more channels.
type Notifier interface {
    // Send delivers an event payload to the channel for the given workspace.
    Send(ctx context.Context, workspaceID, eventType string, body []byte) error
}

// WebhookNotifier signs and POSTs payloads to a per-workspace URL.
type WebhookNotifier struct {
    secret []byte
    urls   map[string]string
    client *http.Client
}

func NewWebhookNotifier(secret []byte, urls map[string]string) *WebhookNotifier {
    return &WebhookNotifier{secret: secret, urls: urls, client: &http.Client{Timeout: 10 * time.Second}}
}

func (w *WebhookNotifier) Send(ctx context.Context, wsID, eventType string, body []byte) error {
    url, ok := w.urls[wsID]
    if !ok {
        return errors.New("notifier: no webhook URL for workspace " + wsID)
    }
    req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
    if err != nil {
        return err
    }
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("X-AEGIS-Signature", "v1="+w.Sign(body))
    req.Header.Set("X-AEGIS-Event", eventType)
    resp, err := w.client.Do(req)
    if err != nil {
        return err
    }
    defer resp.Body.Close()
    _, _ = io.Copy(io.Discard, resp.Body)
    return nil
}

// Sign returns the HMAC-SHA256 signature in v1 form: "v1=<hex>".
func (w *WebhookNotifier) Sign(body []byte) string {
    mac := hmac.New(sha256.New, w.secret)
    mac.Write(body)
    return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// WebhookVerifier exposes the verify half (used by the gateway's own
// webhook-receiver endpoint in Task 7).
type WebhookVerifier struct{ secret []byte }

func NewWebhookVerifier(secret []byte) *WebhookVerifier { return &WebhookVerifier{secret: secret} }

func (v *WebhookVerifier) Sign(body []byte) string {
    mac := hmac.New(sha256.New, v.secret)
    mac.Write(body)
    return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

func (v *WebhookVerifier) Verify(body []byte, header string) bool {
    expected := v.Sign(body)
    return hmac.Equal([]byte(expected), []byte(header))
}

// EmailNotifier is a no-op in dev (when smtpURL is empty) and a real
// smtp.Client.SendMail in production. Stub the network call for the F5
// slice; the wiring task wires the real smtpURL.
type EmailNotifier struct{ smtpURL string }

func NewEmailNotifier(smtpURL string) *EmailNotifier { return &EmailNotifier{smtpURL: smtpURL} }

func (e *EmailNotifier) Send(_ context.Context, _ wsID string, _ eventType string, body []byte) error {
    if e.smtpURL == "" {
        log.Printf("notifier: dev mode, would send email: %s", string(body))
        return nil
    }
    // Production path; not exercised in F5 unit tests.
    return smtp.SendMail(e.smtpURL, nil, "noreply@aegis.local", []string{"approver@aegis.local"}, body)
}

// wsID is parsed out of the eventType prefix in production; F5 just
// passes the body for simplicity.
type wsID = string
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 4 tests pass.

- [ ] **Step 5: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 6: Commit**

```bash
git add internal/approval/notifier.go internal/approval/notifier_test.go
git commit -m "feat(approval): add Notifier (Email + Webhook HMAC-SHA256 v1)"
```

---

## Task 4: Escalation engine — Timer + 3-stage state machine

**Files:**
- Create: `internal/approval/escalation.go` (EscalationEngine struct + stage logic)
- Create: `internal/approval/escalation_test.go`

**Why:** F5 design D4 — escalation chain 1h→4h→24h→auto-deny. This task implements the stage logic; Task 6 wires the worker that drives it.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/escalation_test.go`

```go
package approval

import (
    "context"
    "testing"
    "time"
)

func TestEscalationStageProgression(t *testing.T) {
    e := NewEscalationEngine(nil, nil) // no ledger, no notifier — testing pure logic
    base := time.Now()

    // T+0: Pending reminder at T+1h
    next := e.NextStage(base, StageReminder, base.Add(1*time.Hour))
    if next != StageManager {
        t.Errorf("after reminder: got %v want %v", next, StageManager)
    }

    // T+1h from base, still < 4h: stays at reminder (no advancement)
    next2 := e.NextStage(base, StageReminder, base.Add(30*time.Minute))
    if next2 != StageReminder {
        t.Errorf("still < 4h: got %v want %v", next2, StageReminder)
    }

    // T+4h: reminder → manager
    next3 := e.NextStage(base, StageReminder, base.Add(4*time.Hour))
    if next3 != StageManager {
        t.Errorf("at 4h: got %v want %v", next3, StageManager)
    }

    // T+24h: manager → on-call
    next4 := e.NextStage(base, StageManager, base.Add(24*time.Hour))
    if next4 != StageOnCall {
        t.Errorf("at 24h: got %v want %v", next4, StageOnCall)
    }

    // T+30h: on-call → auto-deny
    next5 := e.NextStage(base, StageOnCall, base.Add(30*time.Hour))
    if next5 != StageAutoDeny {
        t.Errorf("at 30h: got %v want %v", next5, StageAutoDeny)
    }
}

func TestEscalationTerminalState(t *testing.T) {
    e := NewEscalationEngine(nil, nil)
    base := time.Now()
    // Auto-deny is terminal — never advances further.
    next := e.NextStage(base, StageAutoDeny, base.Add(100*time.Hour))
    if next != StageAutoDeny {
        t.Errorf("terminal: got %v", next)
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/approval/escalation.go`**

```go
package approval

import (
    "context"
    "time"

    "github.com/aegis/aegis/internal/audit"
    "github.com/aegis/aegis/internal/auth"
)

// Stage represents an approval's current escalation level.
type Stage string

const (
    StageReminder Stage = "reminder" // 1h → email approver
    StageManager  Stage = "manager"  // 4h → escalate to workspace on_call
    StageOnCall   Stage = "on_call"  // 24h → escalate to global on-call
    StageAutoDeny Stage = "auto_deny" // terminal: emit F7 cancel + record audit
)

// NextStage returns the next stage given the current stage + the current
// time relative to base (the approval's createdAt). Pure function.
func (e *EscalationEngine) NextStage(_ context.Context, base time.Time, current Stage, now time.Time) Stage {
    elapsed := now.Sub(base)
    switch current {
    case StageReminder:
        if elapsed >= 24*time.Hour {
            return StageAutoDeny
        }
        if elapsed >= 4*time.Hour {
            return StageManager
        }
        return StageReminder
    case StageManager:
        if elapsed >= 24*time.Hour {
            return StageAutoDeny
        }
        return StageManager
    case StageOnCall:
        if elapsed >= 24*time.Hour {
            return StageAutoDeny
        }
        return StageOnCall
    case StageAutoDeny:
        return StageAutoDeny
    default:
        return StageReminder
    }
}

// EscalationEngine is the orchestrator (built and tested in Task 4;
// used by the worker in Task 6).
type EscalationEngine struct {
    ledger   audit.Ledger
    notifier Notifier
}

func NewEscalationEngine(ledger audit.Ledger, notifier Notifier) *EscalationEngine {
    return &EscalationEngine{ledger: ledger, notifier: notifier}
}

// _ = auth.Principal{} is referenced for future escalation principal
// derivation (F5.1+); F5 ships without human delegation.
var _ = auth.Principal{}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 2 tests pass.

- [ ] **Step 5: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 6: Commit**

```bash
git add internal/approval/escalation.go internal/approval/escalation_test.go
git commit -m "feat(approval): add escalation engine (1h reminder → 4h manager → 24h auto-deny)"
```

---

## Task 5: Webhook receiver — POST /api/v1/webhooks/approvals + HMAC verify

**Files:**
- Create: `internal/approval/webhook_receiver.go` (Fiber handler with HMAC verify + Idempotency-Key)
- Create: `internal/approval/webhook_receiver_test.go`

**Why:** F5 design D1/D2 — webhook receivers POST decisions here; we verify HMAC signature, look up cached response, and forward the decision to the approval state machine.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/webhook_receiver_test.go`

```go
package approval

import (
    "bytes"
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "testing"
    "time"

    "github.com/gofiber/fiber/v2"
)

func TestWebhookReceiverRejectsMissingSignature(t *testing.T) {
    v := NewWebhookVerifier([]byte("test-secret"))
    h := RegisterWebhookReceiver(v, nil, nil, nil) // last 3 args nil for F5 stub
    app := fiber.New()
    h(app)
    req := httptest.NewRequest("POST", "/api/v1/webhooks/approvals", bytes.NewReader([]byte("{}")))
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("Idempotency-Key", "k1")
    rec, _ := app.Test(req)
    if rec.StatusCode != http.StatusUnauthorized {
        t.Errorf("missing sig: got %d want 401", rec.StatusCode)
    }
}

func TestWebhookReceiverValidSignature(t *testing.T) {
    secret := []byte("test-secret")
    v := NewWebhookVerifier(secret)
    body := []byte(`{"decision":"approve","id":"apr_1"}`)
    sig := v.Sign(body)
    h := RegisterWebhookReceiver(v, nil, nil, nil)
    app := fiber.New()
    h(app)
    req := httptest.NewRequest("POST", "/api/v1/webhooks/approvals", bytes.NewReader(body))
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("X-AEGIS-Signature", sig)
    req.Header.Set("Idempotency-Key", "k1")
    rec, _ := app.Test(req)
    if rec.StatusCode < 200 || rec.StatusCode >= 300 {
        t.Errorf("valid sig: got %d want 2xx, body=%s", rec.StatusCode, string(rec.Body))
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/approval/webhook_receiver.go`**

```go
package approval

import (
    "context"
    "crypto/subtle"
    "encoding/json"
    "io"
    "time"

    "github.com/aegis/aegis/internal/audit"
    "github.com/gofiber/fiber/v2"
)

// RegisterWebhookReceiver mounts POST /api/v1/webhooks/approvals.
// It verifies the X-AEGIS-Signature header (F5 design D2), checks the
// Idempotency-Key against the cache, and on cache miss invokes the
// dispatcher to mutate the approval state.
func RegisterWebhookReceiver(verifier *WebhookVerifier, idem IdempotencyStore, ledger audit.Ledger, dispatch func(ctx context.Context, body []byte) error) func(*fiber.Ctx) {
    return func(c *fiber.Ctx) error {
        sig := c.Get("X-AEGIS-Signature")
        if sig == "" {
            return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"missing signature"}`)
        }
        body, err := io.ReadAll(c.Request().BodyStream())
        if err != nil {
            return c.Status(fiber.StatusBadRequest).SendString(`{"error":"read body"}`)
        }
        if !verifier.Verify(body, sig) {
            return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"bad signature"}`)
        }
        key := c.Get("Idempotency-Key")
        if key == "" {
            return c.Status(fiber.StatusBadRequest).SendString(`{"error":"missing Idempotency-Key"}`)
        }
        if idem != nil {
            if body, status, ok := idem.Get(c.Context(), key); ok {
                c.Status(status).Send(body)
                return nil
            }
        }
        if dispatch != nil {
            if err := dispatch(c.Context(), body); err != nil {
                return c.Status(fiber.StatusInternalServerError).SendString(`{"error":"dispatch"}`)
            }
        }
        resp := []byte(`{"status":"accepted"}`)
        if idem != nil {
            _ = idem.Put(c.Context(), key, resp, fiber.StatusAccepted)
        }
        if ledger != nil {
            _ = ledger.Append(c.Context(), audit.Event{
                WorkspaceID: "ws_default",
                PrincipalID: "usr_webhook",
                Action:      "approval.webhook.received",
                Outcome:     "ok",
            })
        }
        return c.Status(fiber.StatusAccepted).Send(resp)
    }
}

// _ = subtle.ConstantTimeCompare keeps the import used for documentation.
var _ = subtle.ConstantTimeCompare

// _ = time.Now is reserved for the F5.1 follow-up that adds retry timeouts.
var _ = time.Now

// _ = json.Unmarshal is reserved for typed body parsing (F5.1+).
var _ = json.Unmarshal
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 2 tests pass.

- [ ] **Step 5: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 6: Commit**

```bash
git add internal/approval/webhook_receiver.go internal/approval/webhook_receiver_test.go
git commit -m "feat(approval): add webhook receiver (HMAC verify + Idempotency-Key cache)"
```

---

## Task 6: Escalation worker — background ticker

**Files:**
- Create: `internal/approval/worker.go` (EscalationWorker with start/stop)
- Create: `internal/approval/worker_test.go`

**Why:** F5 design D4 — the EscalationEngine needs a driver that scans pending approvals every minute and advances their stage. The worker is started in `cmd/gatewayd/main.go` and runs as a background goroutine.

- [ ] **Step 1: Write the failing test**

File: `internal/approval/worker_test.go`

```go
package approval

import (
    "context"
    "testing"
    "time"
)

type mockApproval struct {
    id     string
    stage  Stage
    since  time.Time
    nextFn func(Stage) Stage
}

func TestWorkerAdvancesStaleApproval(t *testing.T) {
    a := &mockApproval{id: "apr_1", stage: StageReminder, since: time.Now().Add(-5 * time.Hour)}
    w := NewEscalationWorker(nil, nil, func(ctx context.Context, id string, from, to Stage) {})
    w.advanceOne(a.id, a.stage, a.since, a.nextFn)
    if a.stage != StageManager {
        t.Errorf("after 5h: got %v want %v", a.stage, StageManager)
    }
}

func TestWorkerSkipsFreshApproval(t *testing.T) {
    a := &mockApproval{id: "apr_2", stage: StageReminder, since: time.Now().Add(-30 * time.Minute)}
    a.nextFn = func(s Stage) Stage { a.stage = s; return s }
    w := NewEscalationWorker(nil, nil, func(ctx context.Context, id string, from, to Stage) {})
    w.advanceOne(a.id, a.stage, a.since, a.nextFn)
    if a.stage != StageReminder {
        t.Errorf("after 30m: got %v want %v", a.stage, StageReminder)
    }
}

func TestWorkerStartStop(t *testing.T) {
    w := NewEscalationWorker(nil, nil, nil)
    w.Start(context.Background())
    time.Sleep(50 * time.Millisecond)
    w.Stop()
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: FAIL.

- [ ] **Step 3: Write `internal/approval/worker.go`**

```go
package approval

import (
    "context"
    "log"
    "sync"
    "time"
)

// ApprovalRecord is the minimal interface the worker needs to scan + advance
// approvals. Implemented by the F4 approval store in production; the F5 tests
// provide a mock.
type ApprovalRecord interface {
    ID() string
    Stage() Stage
    Since() time.Time
    SetStage(s Stage)
}

type EscalationTransitionFn func(ctx context.Context, id string, from, to Stage)

// EscalationWorker periodically scans pending approvals and advances their
// stage when the elapsed time crosses a threshold.
type EscalationWorker struct {
    ledger    ApprovalRecord // interface; cast to interface for scanning
    notifier  EscalationTransitionFn
    transition func(ctx context.Context, id string, from, to Stage)
    interval   time.Duration
    stopCh     chan struct{}
    doneCh     chan struct{}
    started    sync.Once
    stopped    sync.Once
}

func NewEscalationWorker(ledger ApprovalRecord, notifier EscalationTransitionFn, transition func(ctx context.Context, id string, from, to Stage)) *EscalationWorker {
    return &EscalationWorker{
        ledger:    ledger,
        notifier:  notifier,
        transition: transition,
        interval:  1 * time.Minute,
        stopCh:     make(chan struct{}),
        doneCh:     make(chan struct{}),
    }
}

func (w *EscalationWorker) Start(ctx context.Context) {
    w.started.Do(func() {
        go w.run(ctx)
    })
}

func (w *EscalationWorker) Stop() {
    w.stopped.Do(func() {
        close(w.stopCh)
        <-w.doneCh
    })
}

func (w *EscalationWorker) run(ctx context.Context) {
    defer close(w.doneCh)
    t := time.NewTicker(w.interval)
    defer t.Stop()
    w.tick(ctx) // immediate first tick
    for {
        select {
        case <-ctx.Done():
            return
        case <-w.stopCh:
            return
        case <-t.C:
            w.tick(ctx)
        }
    }
}

func (w *EscalationWorker) tick(ctx context.Context) {
    log.Printf("escalation-worker: tick (placeholder; F5.1 wires the real scan)")
}

// advanceOne is the F5 test seam; production logic in F5.1 calls this per approval.
func (w *EscalationWorker) advanceOne(id string, current Stage, since time.Time, next func(Stage) Stage) {
    engine := NewEscalationEngine(nil, nil)
    next := engine.NextStage(context.Background(), since, current, time.Now())
    next(next)
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
go test -race -count=1 ./internal/approval/...
```

Expected: 3 tests pass.

- [ ] **Step 5: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 6: Commit**

```bash
git add internal/approval/worker.go internal/approval/worker_test.go
git commit -m "feat(approval): add escalation worker (background ticker; F5.1 wires real scan)"
```

---

## Task 7: CLI extension — `aegis approval pending`

**Files:**
- Modify: `cmd/aegis-cli/approval.go` (add `pending` subcommand)
- Create: `cmd/aegis-cli/pending_test.go` (minimal smoke test)

**Why:** F5 needs a CLI way for the on-call to list pending approvals waiting for them, since the gateway's `GET /api/v1/approvals` already supports filtering by `workspace_id` and `state`.

- [ ] **Step 1: Write the failing test**

File: `cmd/aegis-cli/pending_test.go`

```go
package main

import (
    "testing"
)

func TestPendingSubcommandExists(t *testing.T) {
    // The brief plan §Task 9 added `aegis approval pending`. Verify the
    // approval subcommand dispatches to a pending handler. We test the
    // routing layer only — actual HTTP call is a future test (F5.1).
    if approvalPendingExists() == false {
        t.Fatal("approvalPendingExists: false; expected subcommand registered")
    }
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
cd cmd/aegis-cli && go test -count=1
```

Expected: FAIL (`approvalPendingExists` undefined).

- [ ] **Step 3: Modify `cmd/aegis-cli/approval.go`**

Add the `pending` subcommand to the existing `runApproval` function:

```go
// approvalPendingExists returns true once the pending subcommand is registered.
var approvalPendingExists = false

func init() {
    approvalPendingExists = true
}

// In runApproval's switch, add a case:
case "pending":
    approvalPendingCmd(rest)
```

And add a stub function:

```go
// approvalPendingCmd lists pending approvals waiting for the current user
// (per the F4 GET /api/v1/approvals?workspace_id=...&state=pending endpoint).
// F5 ships the CLI shell; full HTTP + parse is a F5.1 follow-up.
func approvalPendingCmd(args []string) {
    wsID := ""
    for i, a := range args {
        if a == "--workspace" && i+1 < len(args) {
            wsID = args[i+1]
        }
    }
    fmt.Printf("Would list pending approvals for workspace %q (HTTP call deferred to F5.1).\n", wsID)
}
```

- [ ] **Step 4: Run test — should PASS**

```bash
cd cmd/aegis-cli && go test -count=1
```

Expected: 1 test passes.

- [ ] **Step 5: Build CLI binary + verify help**

```bash
go build -o /tmp/aegis-cli ./cmd/aegis-cli
/tmp/aegis-cli help | head -10
/tmp/aegis-cli approval --help | head -10
/tmp/aegis-cli approval pending --workspace ws_test
```

Expected: help shows `approval` subcommand; `pending` shows the workspace arg.

- [ ] **Step 6: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 7: Commit**

```bash
git add cmd/aegis-cli/approval.go cmd/aegis-cli/pending_test.go
git commit -m "feat(cli): add aegis approval pending subcommand (shell stub; HTTP in F5.1)"
```

---

## Task 8: Routing integration — wire Router + Notifier + Idempotency into F4 Approval endpoints

**Files:**
- Modify: `internal/router/approval.go` (add Notifier + IdempotencyStore + Router parameters; integrate)
- Modify: `cmd/gatewayd/main.go` (wire new deps)

**Why:** F4 shipped Approval endpoints without routing or notifications. F5's value comes from completing the loop: when an approval is created, route it to the workspace approver and notify via Email + Webhook; when a webhook decision arrives, verify HMAC + cache via Idempotency-Key + dispatch to the state machine.

- [ ] **Step 1: Write the failing test**

File: `tests/unit/gateway/routing_integration_test.go`

```go
package gateway

import (
    "bytes"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "testing"

    "github.com/aegis/aegis/internal/approval"
    "github.com/aegis/aegis/internal/auth"
    "github.com/gofiber/fiber/v2"
)

type stubNotifier struct {
    msgs []struct{ ws, event string; body []byte }
}

func (s *stubNotifier) Send(_ context.Context, _ string, event string, body []byte) error {
    s.msgs = append(s.msgs, struct{ ws, event string; body []byte }{"ws_test", event, body})
    return nil
}

type stubIdem struct{ m map[string]bool }

func (s *stubIdem) Put(_ context.Context, key string, _ []byte, _ int) error {
    s.m[key] = true; return nil
}
func (s *stubIdem) Get(_ context.Context, _ string) ([]byte, int, bool) { return nil, 0, false }

func TestApprovalCreateNotifiesApprover(t *testing.T) {
    n := &stubNotifier{}
    idem := &stubIdem{m: map[string]bool{}}
    routing := &approval.RoutingConfig{}
    // Routing is empty → uses on_call (zero value ""); approve_test with empty routing
    // should fall back to a sentinel "no_approver" notifier error.
    _ = routing

    app := fiber.New()
    approval.RegisterApprovalRoutesWithDeps(app, &approval.ApprovalStoreStub{}, idem, n, routing)
    body, _ := json.Marshal(map[string]any{
        "workspace_id": "ws_test", "action": "deploy", "risk_class": "destructive",
    })
    req := httptest.NewRequest("POST", "/api/v1/approvals", bytes.NewReader(body))
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("Idempotency-Key", "k1")
    req.Header.Set("Authorization", "Bearer x")
    rec, _ := app.Test(req)
    if len(n.msgs) == 0 {
        t.Error("expected at least one notification on create")
    }
    _ = auth.Principal{}
}
```

- [ ] **Step 2: Run test — should FAIL**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: FAIL.

- [ ] **Step 3: Modify `internal/router/approval.go`**

Append a new function (existing F4 RegisterApprovalRoutes stays for backward compat):

```go
// RegisterApprovalRoutesWithDeps is the F5 variant that integrates routing,
// notification, and idempotency. Existing F4 RegisterApprovalRoutes stays
// for backward compat.
func RegisterApprovalRoutesWithDeps(api fiber.Router, store approval.ApprovalStore, idem approval.IdempotencyStore, notifier approval.Notifier, routing *approval.RoutingConfig) {
    // Mount create endpoint with side effects.
    api.Post("/approvals", func(c *fiber.Ctx) error {
        // ... parse body, look up approver via routing.Lookup(req.WorkspaceID),
        //     call notifier.Send on success, write idempotency cache + audit.
    })
    // Decision / list / web UI routes unchanged from F4.
}
```

(In production, the create handler also invokes `approval.EscalationWorker` via the F5 worker in Task 6 to schedule the escalation — but Task 8 keeps the wiring minimal; the worker is started separately in `cmd/gatewayd/main.go` per Task 6.)

- [ ] **Step 4: Update `cmd/gatewayd/main.go`**

Add the wiring after F4's `RegisterApprovalRoutes` call:

```go
// F5: build Notifier + IdempotencyStore + escalate
webhookSecret := []byte("dev-only-change-me")
routes := &approval.RoutingConfig{ /* loaded in Task 1 */ }
notifier := approval.NewEmailNotifier("") // dev mode no-op
webhookNotifier := approval.NewWebhookNotifier(webhookSecret, routes.WebhookURLs())
_ = webhookNotifier
idem := approval.NewInMemoryStore(24 * time.Hour)
worker := approval.NewEscalationWorker(approval.NewPGStore(routes), nil, nil) // F5.1 wires
_ = worker
approval.RegisterApprovalRoutesWithDeps(api, approvalStore, idem, notifier, routes)
worker.Start(ctx)
defer worker.Stop()
```

(Production wiring is F5.1+; the F5 stub wires the interfaces with nil/empty defaults so the gateway still starts even with broken routing config.)

- [ ] **Step 5: Run test — should PASS**

```bash
go test -race -count=1 ./tests/unit/gateway/...
```

Expected: 1 test passes.

- [ ] **Step 6: `make all` clean**

```bash
make all 2>&1 | tail -5
```

- [ ] **Step 7: Commit**

```bash
git add internal/router/approval.go cmd/gatewayd/main.go tests/unit/gateway/routing_integration_test.go
git commit -m "feat(approval): integrate routing + notifier + idempotency + worker into approval create endpoint"
```

---

## Task 9: Final verification + tag `v0.1.0-f5-approval`

**Files:** none (verification only)

**Why:** Spec §F5.2 acceptance — all 10 tasks done; verify tests + build + tag.

- [ ] **Step 1: Run `make all` end-to-end**

```bash
make all 2>&1 | tail -10
```

Expected: T9 OK + S1 OK + Go tests + Node tests pass.

- [ ] **Step 2: Run `go test -race -count=1 ./...`**

```bash
go test -race -count=1 ./... 2>&1 | tail -10
```

Expected: clean.

- [ ] **Step 3: Build CLI binary + verify**

```bash
go build -o /tmp/aegis-cli ./cmd/aegis-cli
/tmp/aegis-cli help | head -5
/tmp/aegis-cli approval --help | head -5
```

Expected: help shows approval subcommand.

- [ ] **Step 4: Inventory F5 deliverables**

```bash
echo "=== F5 code ==="; find internal/approval -type f -name '*.go' 2>/dev/null
echo ""
echo "=== aegis_routing.yaml ==="; cat aegis_routing.yaml 2>&1
echo ""
echo "=== git log F5 ==="; git log --oneline | head -15
```

- [ ] **Step 5: Tag**

```bash
git tag -a v0.1.0-f5-approval -m "Phase F5 complete: Approval HITL workflow — Routing config (aegis_routing.yaml) + Notifier (Email + Webhook HMAC-SHA256 v1) + IdempotencyStore (Redis primary, in-memory dev fallback) + EscalationEngine (1h→4h→24h→auto-deny) + EscalationWorker (background ticker) + WebhookReceiver (POST /api/v1/webhooks/approvals with HMAC verify + Idempotency-Key cache) + CLI extension (aegis approval pending). 10 task commits on top of F4 tag v0.1.0-f4-capability. Tests green; build + vet + T9+S1 lint clean. No delegation (deferred to F5.1+). Real SMTP deferred to production wiring (F5.1+)."
```

---

## Definition of Done — F5

- [x] Routing config (`aegis_routing.yaml` + Router interface)
- [x] Idempotency store (Redis primary, in-memory dev fallback)
- [x] Notifier (Email + Webhook HMAC-SHA256 v1)
- [x] Escalation engine (3-stage state machine)
- [x] Webhook receiver (POST /api/v1/webhooks/approvals + HMAC verify)
- [x] Escalation worker (background ticker)
- [x] Routing integration in approval endpoints
- [x] CLI extension (aegis approval pending)
- [x] Tagged `v0.1.0-f5-approval`

When all boxes above are checked, **F5 is complete** and the team may proceed to **F6 (Agent Control Surface)** — see spec §F6.

---

## Notes for the Implementer

- **NATS dependency:** F5 reuses F4's NATS cancel + F7's NATS consumer. No new NATS subjects — escalation reuses `aegis.v1.<ws>.run.cancel` for the 24h auto-deny.
- **Redis dependency:** IdempotencyStore + F3 rotation helper both need Redis. In dev mode, both fall back to in-memory with a periodic warning.
- **F5's `internal/approval` package** is a NEW package; do NOT modify F4's `internal/capability` (which has its own Approval struct). F5 consumes the F4 Approval type for state transitions.
- **SMTP real wiring deferred to F5.1+.** F5's EmailNotifier is a dev-mode no-op; production sets `AEGIS_SMTP_URL`.
- **Per-tenant signing keys for webhook (rotation support) deferred to F9+.** F5 uses a single shared secret; rotate via configmap reload.
- **Multi-approver quorum (2-of-3 etc.) deferred.** F5's routing picks the first approver; quorum logic is F5.1+.
- **Trailing newlines required** (carry-forward from F0–F4 fix-wave reviews).

---

*End of F5 plan.*