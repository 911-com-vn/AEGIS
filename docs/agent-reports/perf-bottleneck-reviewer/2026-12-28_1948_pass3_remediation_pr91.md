---
agent: perf-bottleneck-reviewer
timestamp: "2026-12-28T19:48:30+07:00"
date: "2026-12-28"
title: "Performance & Bottleneck Remediation (Pass 3 — F20 Metrics Batch, Bounded ListAll, Docker Preflight Cache, Lazy FactoryDetail Tabs)"
scope: "full-repo on origin/main 8240585 (internal/factory/metrics/, internal/cluster/, node-daemon/, admin-console/)"
status: "merged"
pr: "91"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/91"
branch: "perf/pass3-metrics-runs-docker-tabs"
commit: "HEAD"
summary: "PR #91: Deduplicated & batched F20 metrics SQL (12->2 RTTs, 3 duplicate scans eliminated), bounded PostgresRunStore.ListAll (LIMIT 2000), added 60s positive-only TTL cache for docker image inspect (100->1 IPC calls, R8 fail-fast preserved), and lazy-loaded 5 FactoryDetail tabs (-99.8 KB / -73.6%)."
---

# AEGIS Performance & Bottleneck Remediation Report (Pass 3)

- **Agent / Skill:** `perf-bottleneck-reviewer`
- **Timestamp:** `2026-12-28T19:48:30+07:00`
- **PR:** [#91](https://github.com/911-com-vn/AEGIS/pull/91) (`perf/pass3-metrics-runs-docker-tabs`, based on `origin/main` `8240585` after PR #88 & #89 merged; PR #90 also merged)
- **Diff:** 7 files changed (`internal/factory/metrics/postgres_source.go`, `internal/cluster/postgres_run_state.go`, `internal/cluster/postgres_run_state_limit_test.go`, `node-daemon/preflight.mjs`, `node-daemon/daemon.mjs`, `tests/integration/preflight_test.mjs`, `admin-console/src/screens/FactoryDetail.tsx`)

---

## 1. Verified & Measured Optimizations (PR #91)

| # | Severity | File(s) | Bottleneck / Root Cause | Optimization | Before -> After Measurement |
|---|---|---|---|---|---|
| **1** | **HIGH** | `internal/factory/metrics/postgres_source.go` | `PostgresSource.Load` ran **12 sequential DB round-trips**, including **3 duplicate full scans** (`work_items` 2x, `benchmark_trials` 2x, `improvement_proposals` 2x); `Config` ran 2 sequential RTTs. | Deduplicated all 3 scans and consolidated into **2 `pgx.Batch` round-trips** (7 independent reads in Batch 1, 2 dependent `task_budget` + `factory_pr_events` reads in Batch 2); batched `Config` into **1 `pgx.Batch` RTT** (R28 & F19-Δ1 preserved). | `Load`: **12 RTTs (3 duplicate scans) -> 2 batched RTTs (~6x fewer RTTs)**; `Config`: **2 RTTs -> 1 RTT**. |
| **2** | **HIGH** | `internal/cluster/postgres_run_state.go`, `postgres_run_state_limit_test.go` | `PostgresRunStore.ListAll()` ran unbounded `SELECT ... FROM run_state ORDER BY updated_at DESC, run_id ASC` on every 10-second Admin Console poll (`/api/v1/attention`, `/api/v1/runs`, `/api/v1/runs/search`, `aegis_list_runs`). | Added `ListRecent(limit int)` and bounded `ListAll()` with `LIMIT $1` (default `2000`, `AEGIS_RUN_LIST_MAX` configurable, clamped at `10000`) leveraging the `0059` composite index. | Unbounded all-time table scan per 10s poll -> bounded `LIMIT 2000` index scan (`TestRunListAllLimitBoundsAndEnvOverride` PASS). |
| **3** | **HIGH** | `node-daemon/preflight.mjs`, `node-daemon/daemon.mjs`, `tests/integration/preflight_test.mjs` | Every container dispatch executed synchronous `spawnSync('docker', ['image', 'inspect', image])` on the Node event loop (150–600ms Docker IPC stall on Windows/WSL2). | Added `createCachedImageProbe(probe, { ttlMs: 60_000, maxEntries: 64 })` caching ONLY `true` results (10s timeout on raw probe); `false` is NEVER cached so R8 fail-fast & `docker pull` work immediately. | 100 container dispatches within 60s: **100 synchronous Docker IPC calls -> 1 call** (100x reduction; 0 miss caching). |
| **4** | **MEDIUM-HIGH** | `admin-console/src/screens/FactoryDetail.tsx` | After PR #90 split routes, `FactoryDetail` remained a **135.5 KB** eager chunk because all 6 tab components loaded upfront even though users view 1 tab at a time. | Lazy-loaded 5 secondary tabs (`DefinitionTab`, `WorkersTab`, `EvalTab`, `AutomationsTab`, `OperationsTab`) with `React.lazy` + `<Suspense>` (keeping `WorkItemsTab` eager). | Split **99.8 KB** (`EvalTab` 27.0 KB, `OperationsTab` 22.9 KB, `WorkersTab` 18.3 KB, `AutomationsTab` 16.8 KB, `DefinitionTab` 14.8 KB) out of `FactoryDetail` (**-73.6%** off initial `FactoryDetail` chunk). |

---

## 2. Exact Local Verification Results
- `go vet ./...` & `go build ./...`: **PASS**
- `go test -race -count=1 ./internal/factory/metrics/... ./internal/cluster/... ./tests/authz/... ./tests/chaos/... ./tests/trust/...`: **PASS (5/5)**
- `node --test tests/integration/preflight_test.mjs tests/integration/load_bearing_rules_test.mjs`: **PASS (10/10)**
- `node tests/qa/f18_f20_contract_gate.mjs`: **PASS (181/181, FAIL=0, WARN=0)**
- `node tests/lint/no_direct_broker_calls.mjs`: **PASS (`R14 OK`)**
- `admin-console`: `tsc --noEmit` (**PASS**), `vitest` (**41/41 files, 152/152 tests PASS**), `check:ui` (**PASS, 0 violations**), `vite build` (**PASS**).
