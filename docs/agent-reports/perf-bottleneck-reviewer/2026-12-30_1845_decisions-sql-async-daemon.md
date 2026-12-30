---
agent: perf-bottleneck-reviewer
timestamp: "2026-12-30T18:45:20+07:00"
date: "2026-12-30"
title: "Split remaining PG 18 optional-filter SQL and add async worktree/setup helpers"
scope: "internal/factory/{decisions,eval,workitem}, internal/workspace/security, node-daemon/{worktree,agent-run}.mjs, node-daemon/executors/{sdlc,setup_commands}.mjs, cmd/gatewayd/wire_*.go (audit)"
status: "pr_open"
pr: "148"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/148"
branch: "perf/decisions-sql-async-daemon"
commit: "d64bdc3"
summary: "Cleared all 3 deferred items from PR #143 plus 3 extra PG 18 generic-plan traps: split 4 SQL builders (0 allocs on ListTrials/OutUntil, unnest omitted on decisions.List when Text is empty), added async worktree/setup helpers wired into sdlc.mjs and agent-run.mjs, and audited all sql.Open(pgx) call sites (all 4 gatewayd paths use sharedSQLDB)."
---

# AEGIS Performance & Bottleneck Review — Decisions SQL, Remaining PG 18 Traps & Async Daemon Helpers (PR #148)

## Context
- Base commit: `origin/main` @ `02d19b9`
- Worktree: `C:\AEGIS__perf-decisions-sql-async-daemon` (live stack `task-4719`, `gatewayd.exe` PID `25576`, 4 node daemons, Docker `aegis-keycloak`, and `C:\AEGIS__self-factory` untouched)
- Prior merged PRs honored: #143 (10 PG 18 explicit-filter splits), #145 (`knowledge_documents_ws_id_idx`)

## Optimizations Applied (PR #148)

| File | Function | Issue Found | Fix | Evidence Tier |
|---|---|---|---|---|
| `internal/factory/decisions/store.go` | `List` -> `buildDecisionListQuery` | 4 optional `($n = '' OR col = $n)` predicates, `$5 = 0 OR ...`, and always-planned `unnest($6::text[])` + `concat_ws` + `lower` SubPlan | Explicit SQL predicates only; omits `unnest` SubPlan when `f.Text == ""` | `STRUCTURAL_ONLY` |
| `internal/factory/eval/store_pg.go` | `ListTrials` -> `buildListTrialsQuery` | `($2='' OR id > $2)` generic-plan trap | Explicit paginated vs unpaginated SQL branches | `STRUCTURAL_ONLY` |
| `internal/workspace/security/store.go` | `ListFindings` -> `buildListFindingsQuery` | `($2::text='' OR scan_id=$2) AND ($3::text='' OR status=$3)` | Explicit predicates omitting unused filters | `STRUCTURAL_ONLY` |
| `internal/factory/workitem/quota_pg.go` | `OutUntil` -> `buildOutUntilQuery` | `($3 = '' OR engine = $3)` generic-plan trap | Explicit `engine != ""` vs `engine == ""` SQL branches | `STRUCTURAL_ONLY` |
| `node-daemon/worktree.mjs` & `node-daemon/executors/sdlc.mjs` | `createWorktreeAsync`, `discardWorktreeAsync`, `runProfileB` | Sync `execFileSync('git', ...)` and `rmSync` blocking the daemon event loop | Added async counterparts (`execFileAsync`, `fs/promises` `mkdir`/`rm`, `windowsHide: true`); wired `await (deps.worktree ?? createWorktreeAsync)` in `runProfileB` (sync exports preserved) | `STRUCTURAL_ONLY` |
| `node-daemon/executors/setup_commands.mjs` & `node-daemon/agent-run.mjs` | `runSetupCommandsAsync` | Sync `spawnSync('sh', ...)` blocking the event loop | Added async `spawn` + `timeoutMs` timer (`clearTimeout` on close/error); wired top-level `await` in `agent-run.mjs` (sync export preserved) | `STRUCTURAL_ONLY` |

## Audit Completed: `sql.Open("pgx", dsn)` Call Sites
- Scanned all non-test `.go` files across `cmd/` and `internal/`.
- Every production `cmd/gatewayd/` wiring path already prefers `sharedSQLDB` from `pgpoolcfg.OpenSharedSQLDB(sharedPool)` (`AEGIS_PG_MAX_CONNS`):
  - `cmd/gatewayd/wire_outbox.go:21-25` (passed `sharedSQLDB` from `main.go:1341`)
  - `cmd/gatewayd/wire_principals.go:24-28,45-49` (passed `sharedSQLDB` from `main.go:612`)
  - `cmd/gatewayd/wire_workspaces.go:21-25` (passed `sharedSQLDB` from `main.go:614`)
- Only `cmd/aegis-cli/audit_verify.go:41` opens a standalone one-shot CLI connection (appropriate for CLI).

## Before vs After Measurements

| Benchmark / Check | Before | After | Evidence Tier |
|---|---|---|---|
| `BenchmarkBuildDecisionListQuery-10` | Inline static query with 4 optional `OR` + `unnest` | `1329 ns/op`, `432 B/op`, `5 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildListTrialsQuery-10` | `($2='' OR id > $2)` | `0.4150 ns/op`, `0 B/op`, `0 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildListFindingsQuery-10` | 2 optional `::text='' OR` predicates | `2013 ns/op`, `1024 B/op`, `8 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildOutUntilQuery-10` | `($3 = '' OR engine = $3)` | `0.9065 ns/op`, `0 B/op`, `0 allocs/op` | `MICRO_BENCH` |
| PG 18+ Exec #6–#20 generic-plan fallback on 4 queries | Vulnerable (`$n = '' OR col = $n`) | Eliminated structurally (explicit SQL per filter shape) | `STRUCTURAL_ONLY` |
| `decisions.List` unfiltered text search | Always planned `unnest`/text SubPlan | Omitted when `f.Text == ""` | `STRUCTURAL_ONLY` |
| `sdlc.mjs` `runProfileB` / `agent-run.mjs` event-loop stalls | Sync `execFileSync` / `spawnSync` | Non-blocking `await` async helpers | `STRUCTURAL_ONLY` |

> **Pending independent `live-verifier` sign-off:** Real PostgreSQL `EXPLAIN ANALYZE` across Exec #6–#20 was NOT run in this PR. No live latency speedup is claimed.

## Deferred Architectural Recommendations
1. **`internal/runlog/events.go:307`**: `WITH RECURSIVE` CTE still contains `($2 = '' OR run_id = ANY($3) OR COALESCE(subject_stage_run_id, '') <> $2)` — good candidate for a dedicated PR with live Postgres tests.
2. **Legacy sync `NewPostgres*(ctx, dsn)` fallback branches** in `wire_outbox.go`, `wire_principals.go`, `wire_workspaces.go`: harmless today because `main.go` always passes `sharedSQLDB`, but could be simplified in a future cleanup.

## Exact Verification Results
- `go vet ./...`: **PASS** (exit 0)
- `go build ./...`: **PASS** (exit 0)
- `go build -tags nats -o %TEMP%\aegis-perf-nats.exe ./cmd/gatewayd` (temp binary deleted): **PASS** (exit 0)
- `go test -race -count=1 ./internal/factory/decisions ./internal/factory/eval ./internal/workspace/security`: **PASS** (3/3 packages)
- `go test -race -count=1 -run TestBuildOutUntilQuery ./internal/factory/workitem`: **PASS**
- `go test -race -count=1 ./internal/factory/workitem`: **1 unrelated existing shared-DB failure** — `TestPostgresWorkItemStoreIntegration` (`store_pg_test.go:202: 137 of 138 active items had a turn`).
- `go test -run=^$ -bench=BenchmarkBuild -benchmem ./internal/factory/decisions ./internal/factory/eval ./internal/workspace/security ./internal/factory/workitem`: **PASS** (4/4 benchmarks)
- `node --test node-daemon/test-fixtures/async_daemon_helpers_test.mjs node-daemon/test-fixtures/worktree_test.mjs node-daemon/test-fixtures/sdlc_stub_test.mjs`: **PASS** (10/10)
- `node --test node-daemon/test-fixtures/milestone2_wiring_test.mjs`: env-only failure (`ERR_MODULE_NOT_FOUND: ws` in clean worktree without `node_modules`)
- `node --test node-daemon/test-fixtures/workitem_workspace_test.mjs`: 2 env-only failures on Windows (`sh` unavailable for sync `runSetupCommands`)
- `gitnexus_impact` (`repo: "AEGIS"`): Ran upstream impact analysis before editing; `decisions/store.go:threads` reported `CRITICAL` risk and was left completely untouched; `eval.ListTrials`, `security.ListFindings`, `workitem.OutUntil` reported `LOW` risk.
