# AEGIS — Enterprise AI Software Factory & Agent Governance Control Plane

**AEGIS** is a multi-tenant, fail-closed control plane for running, verifying, governing, and auditing autonomous AI coding agents at scale. It combines a high-throughput **Go Gateway (`gatewayd`)**, a sandboxed **Node.js Worker Daemon (`node-daemon`)** supporting multiple AI engines (`claude`, `codex`, `opencode`, `agy`/ACP), **PostgreSQL (`pgvector`) + NATS JetStream** for durable distributed state, and a **React/TypeScript Admin Console**.

---

## Architecture Overview

```mermaid
flowchart LR
    UI["Admin Console\n(React + Vite + TS)"] --> GW["gatewayd\n(Go 1.27 + Fiber v3)"]
    Hooks["GitHub / Slack / Jira\nWebhooks & MCP"] --> GW
    GW --> PG["PostgreSQL + pgvector\n(59 migrations: 0005–0062)"]
    GW <--> NATS["NATS JetStream\n(Dispatch, Cancel, Events)"]
    NATS <--> ND["node-daemon (Node ESM)\nWorktrees · Docker/WSL2 · Harness Verify"]
    ND --> ENG["AI Engines\nclaude · codex · opencode · agy"]
    GW --> AUD["Audit Ledger\n(Append-Only Hash-Chained)"]
```

### Key Subsystems
- **Entry & API (`cmd/gatewayd/`, `internal/router/`):** OIDC & Dev-Auth, Policy Gate, RBAC + Responsible-User Intersection, MCP Server/Policy governance, Approval Broker (CAS), Webhook Ingress, and Outbound SSRF/DLP guards.
- **Software Factory Core (`internal/factory/`):** Blueprint compiler, durable WorkItem state machine (`workitem/`), Best-of-N tournaments, Blind Review isolation, Self-Improvement proposals, Evaluations/Benchmarks (`eval/`), Cost Metrics (`metrics/`), Forge Integrations (`integration/`), and Post-Merge Watchers (`watcher/`).
- **Worker Runtime (`node-daemon/`):** Isolated `git worktree` & Docker/WSL2 container execution, credential scrubbing, outbound WSS tunnel (no inbound ports), async post-run harness verification, and multi-engine adapters (`claude`, `codex`, `opencode`, `agy`).
- **Governance, Org & Memory (`internal/org/`, `internal/memory/`, `internal/audit/`, `internal/budget/`):**
  - **Organization & RBAC:** Workspaces, Teams, 18 fine-grained Permission Grants, Bidirectional Agent Interaction Policies, Acyclic Org Chart (`chain_of_command`), and SHA-256 Workspace Invites.
  - **4-Tier Memory Control Plane:** Workspace / Factory / Agent shared memory pool with provenance, LRU curation protecting locked/user-saved entries, strict Blind Review isolation, and adapter-aware task session rotation.
  - **Audit Ledger & Cost Governance:** Append-only hash-chained PostgreSQL audit ledger and authoritative `task_budget` spend tracking.
- **Admin Console (`admin-console/`):** Lazy-loaded operational UI covering Factories, Work Items, Approvals Inbox, Principals & Org Chart, Workspaces, Nodes, Runs, Knowledge/Memory, Audit Verification, and Factory Quality & Governance.

---

## Software Factory Quality & Governance (6 Built-In Mechanisms)

AEGIS enforces deterministic, script-held quality gates around every AI agent run:

1. **Red-Before / Green-After Prove Gate** (`scripts/prove.sh`, `scripts/prove.ps1`, `node-daemon/executors/verify_commands.mjs`, `internal/factory/workitem/verify_gate.go`):
   - Runs new/modified tests on a detached temp worktree at `merge-base` (**must fail**) before passing on `HEAD` and the full regression suite — eliminating "lazy tests" and blocking agent-spoofed `verify.*` outputs.
2. **Tamper-Proof Risk Sorter** (`factory/risk.py`):
   - Executed from the trusted base branch (`git show origin/main:factory/risk.py | python3 -`) so an agent cannot downgrade its own PR risk. Automatically escalates to `high` on deleted test lines, >400-line diffs, or sensitive paths (`auth`, `billing`, `migrations`, `.github/`, `policy_gate.go`), failing closed on error.
3. **10-Second PR Evidence Cards + Mandatory Undo Plan** (`internal/factory/integration/pr_card.go`):
   - Standardized 6-field card (`Why`, `Before→After Proof`, `2nd-Model Review Score`, `Risk`, `Undo Plan`, `Size`). Rejects shipping/saving when `Undo Plan` is missing or proof is incomplete.
4. **3 Hard Loop Brakes** (`internal/factory/workitem/loop_brakes.go`, `resilience.go`, `store_pg.go`):
   - Stops runaway retries via: (1) Max 3 rounds, (2) **Same-Failure-Twice** normalized SHA-256 failure fingerprinting (transitions directly to `AwaitingHuman`), and (3) Authoritative `task_budget` Spend Cap.
5. **5-Metric Scoreboard & Monthly 10-Job Private Model Race** (`internal/factory/metrics/scoreboard.go`, `internal/factory/eval/model_race.go`):
   - Tracks `Cost / Merged PR` (including discarded attempts + human review time to expose the *Cheap Model Trap*), `Touches / Change`, `Merged / Started`, `Undone Later`, and `Order → Live` lead time, alongside private 10-job head-to-head model benchmarks.
6. **Post-Merge Watcher 4-Step Autonomy Ladder** (`internal/factory/watcher/watcher.go`, `cmd/gatewayd/wire_factory_quality.go`):
   - Opens 24-hour post-merge watches on PR merge (`Watch → Explain → Suggest → Act`) monitoring error rate, p95 latency, and throughput. Auto-act is fail-closed: permitted **only** for `low` risk with Kill Switch OFF and zero touched `auth`/`pay`/`billing`/`migrations`/`data` paths.

---

## Codebase Scale & Layout

*Measured across Git-tracked files (excluding `node_modules/`, `data/`, and compiled binaries):*

| Metric | Value |
| :--- | :--- |
| **Tracked Files** | ~1,900+ files |
| **Total Lines (Code + Docs)** | ~261,000+ lines (~80% executable code, ~20% docs/config) |
| **Test Suite** | 580+ test files (~69,500 lines — **~33%** of executable code) |
| **Database Migrations** | 59 up-only SQL migrations (`db/migrations/0005` → `0062`) |
| **GitNexus Code Graph** | 15,791 symbols · 58,956 relationships · 697 clusters · 300 flows |

| Directory | Purpose |
| :--- | :--- |
| `cmd/gatewayd/` | Gateway entrypoint & modular `wire_*.go` subsystem wiring |
| `internal/factory/` | Software Factory core (blueprint, workitem, worker, eval, metrics, integration, watcher, selfimprove) |
| `internal/router/` | HTTP/REST & MCP routes, AuthZ, Policy Gate, Approvals, Factory Quality API |
| `internal/org/`, `memory/`, `audit/`, `budget/`, `cluster/`, `queue/`, `workspace/` | Multi-tenant governance, memory control plane, hash-chained audit, NATS dispatch |
| `node-daemon/` | Sandboxed Node ESM worker daemon, worktree/Docker isolation, harness verifier |
| `admin-console/` | React 19 + TypeScript + Vite + Tailwind Admin Console |
| `db/migrations/` | Checksum-verified, up-only PostgreSQL migrations (`0005`–`0062`) |
| `factory/` & `scripts/` | Deterministic `risk.py` sorter, `prove.sh`/`prove.ps1` harness, local sync scripts |
| `tests/` | Integration, E2E (`factory.e2e.mjs`), and boundary/security lint gates |
| `docs/` | Architecture specs (`docs/superpowers/specs/`), PRDs, and agent audit reports (`docs/agent-reports/INDEX.md`) |

---

## Quick Start (Local Development)

### Prerequisites
- **Go** `1.27+`
- **Node.js** `20+` & **pnpm** (for `admin-console`)
- **PostgreSQL** `16+` with `pgvector`
- **NATS Server** `2.10+` with JetStream (`nats-server -js`)
- **Docker** (or WSL2 Docker on Windows) for container-isolated workers

### 1. Start Infrastructure & Apply Migrations
```bash
# Option A: Start local NATS via Docker Compose
docker compose -f docker-compose.dev.yml up -d nats

# Apply PostgreSQL migrations (0005..0062)
DATABASE_URL="postgres://postgres:postgres@127.0.0.1:5432/aegis?sslmode=disable" bash db/migrations/run.sh
```

### 2. Build & Run `gatewayd`
```bash
# Linux / macOS
go build -o gatewayd ./cmd/gatewayd
AEGIS_DEV_AUTH=1 AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1 ./gatewayd

# Windows (PowerShell)
& "c:\go\bin\go.exe" build -o gatewayd.exe ./cmd/gatewayd
$env:AEGIS_DEV_AUTH="1"; $env:AEGIS_DEV_ALLOW_PLAINTEXT_TAP="1"; .\gatewayd.exe
```
The gateway listens on `http://127.0.0.1:8443` by default.

### 3. Run a Worker Node (`node-daemon`)
```bash
node node-daemon/daemon.mjs \
  --node-id=node_local_01 \
  --gateway-url=ws://127.0.0.1:8443/aegis/v1/tunnel \
  --nats-url=nats://127.0.0.1:4222
```

### 4. Run Admin Console
```bash
cd admin-console
pnpm install
pnpm dev
```

---

## Testing, Linting & Quality Gates

```bash
# Run all linters, unit tests, integration tests, and node healthcheck
make all

# Go unit & race tests
go test -race -count=1 ./internal/...

# Node daemon unit tests
node --test "node-daemon/test-fixtures/*_test.mjs"

# Admin Console type-check & production build
cd admin-console && pnpm exec tsc --noEmit && pnpm run build

# Red-Before / Green-After proof harness
bash scripts/prove.sh --test-cmd "go test ./internal/factory/workitem -run TestLoopBrake"

# Tamper-proof Risk Sorter (executed from origin/main)
git show origin/main:factory/risk.py | python3 - --base origin/main --head HEAD
```

### CI Workflows (`.github/workflows/`)
- **`ci.yml`:** Lint + Go/Node unit tests, Knowledge Graph import-cycle gate (R15), clean-DB Migrations bootstrap, Factory E2E (Gateway + NATS TLS + Node), and Docker-in-Docker container isolation tests.
- **`admin-console.yml`:** TypeScript type-check, unit tests, and Vite production build.

---

## Documentation & Engineering Protocols

- **[AGENTS.md](AGENTS.md):** GitNexus impact-analysis workflow, Spec-Driven Implementation Protocol (`F15`–`F21`), migration prefix rules (R7), and Cloud ↔ Local PR workflow.
- **[docs/superpowers/specs/](docs/superpowers/specs/):** Implementation specs and Software Factory progress tracker.
- **[docs/agent-reports/INDEX.md](docs/agent-reports/INDEX.md):** Chronological archive of security, performance, dead-code, and live-verification audit reports.
