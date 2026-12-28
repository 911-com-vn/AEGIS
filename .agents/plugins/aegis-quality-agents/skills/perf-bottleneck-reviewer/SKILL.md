---
name: perf-bottleneck-reviewer
description: >-
  Use this skill when the user asks to review system improvements, find
  performance bottlenecks, diagnose memory/goroutine/connection leaks, optimize
  SQL/NATS/Redis/Node-Daemon/Frontend throughput in AEGIS, and open a
  benchmarked optimization PR.
---

# AEGIS Performance, Bottleneck & Improvement Playbook

## 1. Bottleneck Audit Dimensions

Inspect actual hot paths end-to-end across all 5 runtime layers:

1. **Go Concurrency, Memory & Hot Paths (`cmd/gateway*`, `internal/`):**
   - **Lock contention:** Check `sync.Mutex`/`sync.RWMutex` held across network/DB/NATS calls (e.g., WS frame handlers, `IsRevoked`, NATS consumer callbacks, `stream.Hub`).
   - **Unbounded state growth:** Audit in-memory maps/slices (`stream.Hub.runs`, `recentIDs`, `statusHistory`, `RunAccountant`, `CardStateStore`, caches) for missing eviction/TTL/Close hooks.
   - **Goroutine & timer leaks:** Verify background tickers/loops select on `ctx.Done()`, call `defer ticker.Stop()`, and clean up timers.
   - **Startup/shutdown latency:** Check graceful drain ordering (`DrainActiveTunnelsWave` before `app.Shutdown()`), connection pool sizing, and startup hydration loops.
2. **PostgreSQL & Data Access (`internal/**/store*.go`, `db/migrations/`):**
   - **N+1 query loops:** Identify loops issuing `QueryRow`/`Exec` per item (replace with batch `ANY($1)`, `JOIN`, or `pgx.Batch`).
   - **PG 18+ Prepared-Statement Generic-Plan Trap:** NEVER use optional-filter SQL like `($2 = '' OR factory_id = $2)` on composite-indexed columns in `pgx` prepared queries — PG switches to generic-plan `Bitmap/Seq Scan + Sort` on **Execution #6+**. Split into explicit SQL branches (`fqScopedQuery` pattern).
   - **Connection Pool Consolidation:** Reuse `internal/pgpoolcfg` shared bounded `*pgxpool.Pool` (`AEGIS_PG_MAX_CONNS`, default 25) + `stdlib.OpenDBFromPool`; never create unbounded per-subsystem pools.
   - **Missing indexes & heavy scans:** Cross-check `WHERE`/`ORDER BY` clauses against DDL indexes in `db/migrations/0005`–`0063`.
   - **Missing pagination / unbounded `SELECT`:** Flag queries without `LIMIT` or tenant/time-window bounds (e.g., `AEGIS_RUN_LIST_MAX`, Scoreboard `LIMIT 2000`).
   - **R7 Rule:** If adding a new index, NEVER edit shipped migrations (`0005`–`0063`); create a new up-only migration after checking `git fetch origin` for the highest 4-digit prefix across `origin/main` and `origin/claude/*`.
3. **NATS JetStream, Redis/Asynq & Orchestration (`cmd/gateway/nats_consumer.go`, `internal/queue/`, `internal/cluster/`):**
   - Inspect `Fetch` batch sizes, `AckSync` hot paths, dispatch claim latency, fair-share queue scheduling, and `ws_change_outbox` `SKIP LOCKED` batching.
4. **Node-Daemon & Container Runtime (`node-daemon/`):**
   - Check warm container pool utilization, pre-warmed repo mirror cache (`executors/repo_cache.mjs`), `event_outbox` / `hook_spool` disk I/O, event-loop delay spikes (never run multi-second `spawnSync` verification on the daemon event loop — use `*Async` spawn helpers), positive-only `docker image inspect` TTL caching (preserving R8 fail-fast on misses), and child process tree cleanup on both Linux and Windows (`/T`).
5. **Admin Console SPA (`admin-console/`):**
   - Check Vite bundle size & chunking (`internal/console/dist`, `React.lazy` route & secondary-tab splitting — ALWAYS measure on the actual combined commit, never subtract numbers across separate branches or stale baselines!), excessive polling intervals (`refetchInterval` / `staleTime`), missing `useMemo`/virtualization on large SSE event streams, and redundant API refetches.

## 2. Measure → Optimize → Verify → PR Workflow

1. **Baseline First:** Record concrete before-metrics (Go `go test -bench -benchmem`, SQL query count per request, allocations/op, RSS/goroutine count, or Vite chunk sizes).
2. **Impact Analysis:** Run `gitnexus_impact` on every modified symbol.
3. **Isolated Branch:**
   `git fetch origin; git -c core.autocrlf=false worktree add -b perf/<topic> C:\AEGIS__perf-<topic> origin/main`
4. **Targeted Optimization + Tests:**
   - Keep optimizations small, readable, and strictly preserving all security/durability guarantees (never drop `AckSync`, CAS, or audit rows).
   - Add a unit test or benchmark proving the improvement (and a `-race` test for any concurrency change).
5. **Verification Gate:**
   - `cmd /c "c:\go\bin\go.exe vet ./..."`, `build ./...`, and `build -tags nats -o %TEMP%\aegis-perf-nats.exe ./cmd/gatewayd` (clean up temp binary)
   - `cmd /c "c:\go\bin\go.exe test -race -count=1 <affected packages>"`
   - `cmd /c "c:\go\bin\go.exe test -bench=. -benchmem <benchmarked package>"`
   - If Node touched: `node --test node-daemon/test-fixtures/*_test.mjs`
   - If FE touched: `pnpm --dir admin-console exec tsc --noEmit`, `pnpm --dir admin-console test`, `pnpm --dir admin-console run check:ui`, `pnpm --dir admin-console run build:embed`
6. Commit, push, and open PR with a **Before vs After** table that includes an explicit **`Evidence Tier`** column (`MICRO_BENCH` | `STRUCTURAL_ONLY` | `LIVE_SYSTEM`) — never present structural RTT counts or estimates as live latency, account for synchronous `audit_ledger` HTTP `GET` floor (~50–55 ms), never write into `docs/agent-reports/live-verifier/`, and note **"Pending independent `live-verifier` sign-off"** for every infrastructure/live-system optimization.

## 3. Mandatory Activity Report Archiving

Every run (including `audit_only` runs with 0 PRs) MUST archive its full report so the user can review activity by **time** and **agent type**:

1. Write `docs/agent-reports/perf-bottleneck-reviewer/<YYYY-MM-DD>_<HHMM>_<slug>.md` with YAML frontmatter:
   ```yaml
   ---
   agent: perf-bottleneck-reviewer
   timestamp: "YYYY-MM-DDTHH:MM:SS+07:00"
   date: "YYYY-MM-DD"
   title: "<Short run title>"
   scope: "<Packages / layers audited>"
   status: "pr_open" # merged | pr_open | audit_only | blocked
   pr: "<PR number or empty>"
   pr_url: "<GitHub PR URL or empty>"
   branch: "<Branch name or —>"
   commit: "<Short SHA or —>"
   summary: "<One-line summary of bottlenecks fixed and key Before -> After gains>"
   ---
   ```
2. Include Optimizations table (with Before -> After numbers), Deferred Architectural Recommendations, and Exact Verification Results.
3. If working in a sibling worktree, save the report in the worktree (commit with PR) AND mirror it to `c:\AEGIS\docs\agent-reports\perf-bottleneck-reviewer\`.
4. Run `node docs/agent-reports/rebuild-index.mjs` in `c:\AEGIS` (and in the worktree if present) to regenerate `docs/agent-reports/INDEX.md`.
