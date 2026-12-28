---
agent: live-verifier
timestamp: "2026-12-28T20:30:00+07:00"
date: "2026-12-28"
title: "Independent Live Verification & Benchmark Audit (Pass 1 & Pass 2: PRs #84, #88, #89, #90 + Pass 3 #91 Spot-Check)"
scope: "full-stack live verification on real PostgreSQL 18.3, compiled gatewayd binaries, real Docker Desktop 29.10.2, Node v24.13.1, and real Vite builds (21341d3 / e11a80b -> 0dcfe6f, plus edb1d77 spot-check)"
status: "partial"
pr: "84, 88, 89, 90 (+91 spot-check)"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/90"
branch: "21341d3 -> 0dcfe6f (plus edb1d77)"
commit: "0dcfe6f"
summary: "Independent live verification of PRs #84/#88/#89/#90 (+ #91 spot-check): 10 VERIFIED_LIVE, 5 PARTIAL_DIFFERENCE, 0 UNVERIFIED, 0 REGRESSION_OR_FALSE; uncovered 0063 generic-plan bypass on pgx prepared statements, ~55ms synchronous audit_ledger HTTP GET floor, stale PR #90 FE baseline, and cross-branch subtraction in PR #91."
---

# AEGIS Independent Live Verification & Benchmark Audit Report

- **Agent / Role:** `live-verifier` (independent adversarial QA & performance verification — zero production code modified)
- **Timestamp:** `2026-12-28T20:30:00+07:00`
- **Commits Verified:**
  - **Pass 1 Before:** `e11a80b` (pre-PR #84)
  - **Pass 2 Before:** `21341d3` (pre-PRs #88, #89, #90)
  - **After (`origin/main`):** `0dcfe6f` (includes merged PRs #84, #88, #89, #90)
  - **Pass 3 Spot-Check (`origin/perf/pass3-metrics-runs-docker-tabs`, unmerged PR #91):** `edb1d77` (explicitly labeled wherever tested)
- **Live Test Infrastructure (Real Services on This Host):**
  - **PostgreSQL:** Local `PostgreSQL 18.3` (`127.0.0.1:5432`), throwaway DB `aegis_live_verify_20261228`, 59 migrations (`0005`..`0063`, 103 tables), seeded with `5,000` `run_state`, `2,000` `factory_pull_requests`, `1,000` `work_items`, `1,000` `task_budget`, and `500` each in `factory_pr_cards`, `factory_risk_assessments`, `factory_post_merge_watches`, `auth_event_journal`, `node_machine_metrics`, and `capabilities` across 5 workspaces / 5 factories + `ANALYZE`.
  - **Compiled Gateway Binaries:** Real `gatewayd-before.exe` (`21341d3`), `gatewayd-after.exe` (`0dcfe6f`), and `gatewayd-pass3.exe` (`edb1d77`) built with Go `1.27.1`, booted on ephemeral loopback ports (`127.0.0.1:18081..18083`) with `AEGIS_DEV_AUTH=1`.
  - **Docker & Node:** Docker Engine `29.10.2` (real local `company/aegis-worker:v2.0` image), Node `v24.13.1`, pnpm `10.30.3`.
  - **CPU:** Intel Xeon Platinum 8269CY @ 2.50 GHz (Windows amd64).

---

## 1. Claimed vs Live-Verified Scorecard

| # | PR / SHA | Item | Author Claim | Live-Verified Measurement (Before -> After) | Verdict |
|---|---|---|---|---|---|
| 1 | `#84` (`e11a80b -> 0dcfe6f`) | Migration `0059` hot-path indexes (4 indexes) | Eliminates sequential scans + sorts on `auth_event_journal`, `run_state`, `capabilities`, `node_machine_metrics`. | **3 of 4 fired cleanly:** `auth_event_journal` `16.272 -> 2.582 ms` (**6.3x**, `Seq Scan` -> `Index Scan`); `node_machine_metrics` `14.164 -> 3.686 ms` (**3.8x**); `run_state` unbounded `228.435 -> 124.667 ms` (**1.83x**; with `LIMIT 2000`: `219.631 -> 94.113 ms`, **2.33x**, `-51%` buffers). **1 unused at seeded scale:** `capabilities` (`ListBySubject`, 20 rows/subject) still picked pre-existing `capabilities_subject_idx` + `Sort` (`1.098 -> 1.180 ms`, 13 buffers). | **`PARTIAL_DIFFERENCE`** |
| 2 | `#88` (`21341d3 -> 0dcfe6f`) | Migration `0063` composite factory quality indexes (4 indexes) | Composite `(workspace_id, factory_id, ts DESC)` eliminates full scans/filesorts on PR #86/#87 quality queries. | **Literal / custom plans (runs 1–5):** All 4 fire `Index Scan` cleanly (`pr_cards` `4.994 -> 2.670 ms`, `risk` `5.065 -> 3.059 ms`, `watches` `4.656 -> 2.740 ms`, `pull_requests` `27.235 -> 20.698 ms`). **LIVE PLANNER TRAP:** Under default `plan_cache_mode=auto`, `pgx` prepared statements with `($2 = '' OR factory_id = $2)` switch `factory_pr_cards` to a **generic plan on Execution #6** (`Bitmap Index Scan` on `workspace_id` only + filter + `Sort`: **`5.837 ms`**, slower than BEFORE's `4.994 ms`!), and `fid="default"` (`$2=''`) falls back to `Seq Scan + Sort` (`9.066 ms`). | **`PARTIAL_DIFFERENCE`** |
| 3 | `#89` (`21341d3 -> 0dcfe6f`) | `CountOpsTables` (`pgx.Batch`) | `18 RTTs -> 1 RTT` (no live ms reported). | **SQL (`30 iters`, loopback):** `p50 8.39 -> 2.08 ms` (**4.03x faster, -75.2%**), `p95 10.34 -> 2.90 ms`. **Live HTTP `GET /api/v1/system/ops-status`:** `p50 66.68 -> 60.41 ms` (`-6.27 ms`, `-9.4%`; `p95 71.45 -> 63.63 ms`) — exact SQL gain preserved, masked at HTTP layer by ~55 ms synchronous `audit_ledger` write per GET. | **`VERIFIED_LIVE`** |
| 4 | `#88` (`21341d3 -> 0dcfe6f`) | `GET /scoreboard` SQL batching + `LIMIT 2000` | `5 sequential RTTs + unbounded PR scan -> 1 pgx.Batch RTT + bounded LIMIT 2000` (no live ms reported). | **SQL (`30 iters`, loopback, 400 matching PRs):** `p50 5.56 -> 4.31 ms` (**1.29x, -22.5%**), `p95 8.07 -> 5.53 ms` (**1.46x**). **Live HTTP `GET .../scoreboard`:** `p50 63.03 -> 62.28 ms` (`-0.75 ms`, flat within noise; `p95 67.36 -> 70.98 ms`) due to ~55 ms synchronous `audit_ledger` append floor. | **`PARTIAL_DIFFERENCE`** |
| 5 | `#89` (`21341d3 -> 0dcfe6f`) | N+1 bulk write batching (`BulkInsertRecords`, `CreateFindings`, `PutPolicy`) | `O(N) RTTs -> 1 RTT` (no live ms reported). | **Live Postgres (`50 rows/tx`, 25 iters, loopback):** `BulkInsertRecords_50`: `p50 28.81 -> 10.30 ms` (**2.80x**, `p95 34.49 -> 12.36 ms`); `CreateFindings_50`: `p50 29.09 -> 12.99 ms` (**2.24x**, `p95 33.60 -> 14.97 ms`); `PutPolicy_50`: `p50 28.33 -> 9.83 ms` (**2.88x**, `p95 33.75 -> 12.68 ms`). | **`VERIFIED_LIVE`** |
| 6 | `#89` (`21341d3 -> 0dcfe6f`) | Consolidate `gatewayd` into 1 shared bounded Postgres pool (`MaxConns=25`) | `14 separate pools (unbounded burst) -> 1 shared bounded pool (MaxConns=25)`. | **Live `pg_stat_activity` on compiled `gatewayd`:** Startup idle: **`11 -> 3` conns (-72.7%)**; after sequential load: **`12 -> 4` (-66.7%)**; during/post 16-way concurrent burst: **`22 -> 17` (-22.7%)**. Confirmed only 1 `pgpoolcfg.NewPool` in `cmd/gatewayd`. Startup RSS: `33.1 -> 30.4 MB`. | **`VERIFIED_LIVE`** |
| 7 | `#88` (`21341d3 -> 0dcfe6f`) | Async Node-Daemon `runHarnessVerifyAsync` | 250ms cmd w/ 15ms timer: `432ms / 0 ticks -> 406ms / 22 ticks (0ms freeze)`. | **300ms Node cmd w/ 15ms timer (3 trials, `exit_code=0`, `suite_ok=true`):** Before (`21341d3`): `843–885 ms`, **`0 ticks`** (100% frozen). After (`0dcfe6f`): `677–697 ms` (**-20.3% faster**), **`42–43 ticks`**, `p95 tick lag = 1.44–2.57 ms`, `max tick lag = 10.99–12.91 ms` (Windows 15.6ms timer granularity; zero freeze). | **`VERIFIED_LIVE`** |
| 8 | `#90` (`21341d3 -> 0dcfe6f`) | Admin Console route-level `React.lazy` splitting | `~730 KB -> 443.11 KB (135.03 KB gzip) — -39.3% (-287 KB)` across 32 lazy chunks. | **Real `pnpm run build`:** Before (`21341d3`): `index-wNCxusqq.js` = **`898.98 kB` raw (`237.69 kB` gzip)**, 1 JS chunk. After (`0dcfe6f`): `index-CUfjPxA2.js` = **`443.11 kB` raw (`135.03 kB` gzip)**, 33 JS chunks (`FactoryDetail`: `135.01 kB / 31.84 kB gzip`). **Actual cut: `-50.71%` raw (`-455.87 kB`), `-43.19%` gzip (`-102.66 kB`)** — *better than claimed*, but author used a stale pre-PR #86 baseline! `tsc`, `vitest` (41/41, 152/152), `check:ui` all PASS. | **`PARTIAL_DIFFERENCE`** |
| 9 | `#84` (`e11a80b -> 0dcfe6f`) | `publishToHub` stdout burst DB caching | `1.000 -> 0.000` authoritative DB queries/op. | `BenchmarkPublishToHub_StdoutBurst-10`: `5,601–8,446 ns/op`, **`0 record_queries/op`**, `390 B/op`, `4 allocs/op`. | **`VERIFIED_LIVE`** |
| 10 | `#84` (`e11a80b -> 0dcfe6f`) | `internal/redact` fast-path pre-filters | `CleanShort`: `2,544 ns / 0 allocs`; `CleanLong`: `6,903 ns / 0 allocs`. | `BenchmarkRedact_CleanShort-10`: **`2,694–2,716 ns/op, 0 B/op, 0 allocs/op`**; `CleanLong`: **`7,474–7,603 ns/op, 0 B/op, 0 allocs/op`**; `WithPII`: `58,000–58,252 ns/op`. | **`VERIFIED_LIVE`** |
| 11 | `#84` (`e11a80b -> 0dcfe6f`) | `internal/tls/crl.go` `RWMutex` + lock-free reload | `BenchmarkRevokedParallel-10`: `440.6 -> 112.6 ns/op`. | `BenchmarkRevokedParallel-10`: **`117.9–118.1 ns/op, 3 B/op, 1 allocs/op`**. | **`VERIFIED_LIVE`** |
| 12 | `#84` (`e11a80b -> 0dcfe6f`) | `routeadapter` pooled SSRF-guarded proxy client | `0.42 ms / 0.00033 conn/op / 8.4 KB`. | `BenchmarkBackendProxy_Pooled-10`: **`0.334–0.337 ms/op`, `0.00028–0.00029 tcp_conns/op`, `7.8 KB/op`**. | **`VERIFIED_LIVE`** |
| 13 | `#84` (`e11a80b -> 0dcfe6f`) | `node-daemon/event_outbox.mjs` cached size/dir | 2,000 stalled sends: `2,411.78 -> 946.76 ms (2.55x)`. | Real disk spill (2,000 sends, `301,780 bytes` written): **`2,521.24 ms (e11a80b) -> 953.67 ms (0dcfe6f)`** (**2.64x faster, -62.2%**). | **`VERIFIED_LIVE`** |
| 14 | `#90` (`21341d3 -> 0dcfe6f`) | `automation.LaneLocker` ref-counted eviction | `208.1 ns/op, 16 B/op, 1 alloc/op`, 0 retained. | `BenchmarkLaneLockerEphemeral-10`: **`187.0–193.0 ns/op, 16 B/op, 1 allocs/op`**. | **`VERIFIED_LIVE`** |
| 15 | `#91` *(spot-check `edb1d77`, unmerged)* | `createCachedImageProbe` (`docker image inspect`) | 100 calls -> 1 call (150–600ms Windows Docker IPC avoided; misses not cached). | **Real Docker 29.10.2 (`company/aegis-worker:v2.0`, 20 calls):** Uncached = **`6,206.5 ms` total** (mean `310.32 ms`, p50 `298.97 ms`, p95 `372.39 ms`). Cached (`edb1d77`) = **`279.91 ms` total** (1 Docker call `279.18 ms` + 19 cache hits `0.0245 ms` mean, **22.17x speedup**). Miss check: `miss1=false, miss2=false, underlying_calls=2` (R8 fail-fast verified). *(Not yet on `origin/main` `0dcfe6f`.)* | **`VERIFIED_LIVE`** *(on `edb1d77`)* |
| 16 | `#91` *(spot-check `edb1d77`, unmerged)* | Bounded `PostgresRunStore.ListAll()` (`LIMIT 2000`) | Replaces unbounded scan with `LIMIT 2000` using `0059` index. | **Live HTTP `GET /api/v1/runs` (5,000 seeded rows):** `0dcfe6f` (unbounded): **`1,568,662 B`, `p50 156.37 ms / p95 214.44 ms`** -> `edb1d77` (`LIMIT 2000`): **`627,336 B (-60.0%)`, `p50 101.37 ms (-35.2%) / p95 113.14 ms (-47.2%)`**. *(Not yet on `origin/main` `0dcfe6f`.)* | **`VERIFIED_LIVE`** *(on `edb1d77`)* |
| 17 | `#91` *(spot-check `edb1d77`, unmerged)* | `metrics.PostgresSource.Load` (`12 -> 2` RTTs) | `12 RTTs (3 dup scans) -> 2 batched RTTs (~6x fewer RTTs)`. | **Live Postgres (`30 iters`, loopback):** `0dcfe6f` `p50 20.41 ms / p95 25.33 ms` -> `edb1d77` `p50 17.49 ms / p95 22.18 ms` (**1.17x faster p50, -14.3%** on loopback; structural RTT drop is real, but loopback wall-clock is query-CPU-bound). | **`PARTIAL_DIFFERENCE`** *(on `edb1d77`)* |
| 18 | `#91` *(spot-check `edb1d77`, unmerged)* | Lazy `FactoryDetail` tabs | `-73.6% off initial FactoryDetail chunk (135.5 KB -> 99.8 KB split out)`. | **METHODOLOGICAL ERROR CAUGHT:** `edb1d77` branched from `8240585` *before* PR #90 (`0dcfe6f`), so `edb1d77` has **no `FactoryDetail-*.js` chunk**! Real `vite build` on `edb1d77`: `index-DUmlaAfy.js` = `802.37 kB` (`217.14 kB` gzip) + 5 tab chunks totaling `99.78 kB`. Author subtracted chunk sizes across two unmerged branches. | **`PARTIAL_DIFFERENCE`** *(on `edb1d77`)* |

*(Primary scope PRs #84/#88/#89/#90 on `origin/main` `0dcfe6f`: **10 `VERIFIED_LIVE`**, **4 `PARTIAL_DIFFERENCE`**, **0 `UNVERIFIED`**, **0 `REGRESSION_OR_FALSE`**. Including Pass 3 `edb1d77` spot-check: **12 `VERIFIED_LIVE`**, **6 `PARTIAL_DIFFERENCE`**.)*

---

## 2. Raw Evidence Excerpts

### 2.1 Real PostgreSQL 18.3 `EXPLAIN (ANALYZE, BUFFERS)` (`aegis_live_verify_20261228`)

```text
--- [BEFORE] Q1: auth_event_journal (LIMIT 50) ---
 Limit  (actual time=13.829..15.541 rows=50.00 loops=1)  Buffers: shared hit=6
   ->  Sort (top-N heapsort Memory: 36kB) -> Seq Scan on auth_event_journal
 Execution Time: 16.272 ms

--- [AFTER] Q1: auth_event_journal (LIMIT 50) ---
 Limit  (actual time=0.105..1.941 rows=50.00 loops=1)  Buffers: shared hit=1 read=2
   ->  Index Scan using idx_auth_event_journal_created_at on auth_event_journal
 Execution Time: 2.582 ms

--- [BEFORE] Q2a/Q2b: run_state ListAll (5,000 rows / LIMIT 2000) ---
 Unbounded: Sort (quicksort 622kB) -> Seq Scan on run_state  Buffers: shared hit=131  Execution Time: 228.435 ms
 LIMIT 2000: Limit -> Sort (top-N heapsort 628kB) -> Seq Scan  Buffers: shared hit=131  Execution Time: 219.631 ms

--- [AFTER] Q2a/Q2b: run_state ListAll (5,000 rows / LIMIT 2000) ---
 Unbounded: Index Scan using idx_run_state_updated_at_run_id  Buffers: shared hit=131 read=26  Execution Time: 124.667 ms
 LIMIT 2000: Limit -> Index Scan using idx_run_state_updated_at_run_id  Buffers: shared hit=64  Execution Time: 94.113 ms

--- [AFTER] Q3: capabilities ListBySubject (20 rows/subject) ---
 Sort (quicksort 26kB) -> Bitmap Heap Scan -> Bitmap Index Scan on capabilities_subject_idx
 Buffers: shared hit=13  Execution Time: 1.180 ms   (BEFORE: 1.098 ms, identical plan)

--- [AFTER] Q5a: factory_pr_cards literal / custom plan ---
 Limit -> Index Scan using idx_factory_pr_cards_ws_factory_created
   Index Cond: ((workspace_id = 'ws_bench') AND (factory_id = 'fac_01H00000000000000000000001'))
 Buffers: shared hit=10 read=2  Execution Time: 2.670 ms   (BEFORE: Seq Scan+Sort 4.994 ms)

--- [AFTER] Q5c: factory_pr_cards Execution #6 under plan_cache_mode=auto (pgx prepared stmt!) ---
 Limit  (cost=26.22..26.28 rows=26 width=74) (actual time=3.273..5.091 rows=50.00 loops=1)
   Buffers: shared hit=26
   ->  Sort (Sort Key: created_at DESC, quicksort Memory: 38kB)
         ->  Bitmap Heap Scan on factory_pr_cards
               Filter: (($2 = ''::text) OR (factory_id = $2))
               Rows Removed by Filter: 100
               ->  Bitmap Index Scan on idx_factory_pr_cards_ws_factory_created
                     Index Cond: (workspace_id = $1)
 Execution Time: 5.837 ms   <-- REGRESSION VS CUSTOM PLAN (2.670 ms) AND BEFORE (4.994 ms)!

--- [AFTER] Q8a / Exec #6: factory_pull_requests (Scoreboard, LIMIT 2000) ---
 Limit -> Index Scan using idx_factory_pull_requests_ws_factory_opened
   Index Cond: ((workspace_id = 'ws_bench') AND (factory_id = 'fac_01H00000000000000000000001'))
 Buffers: shared hit=72  Execution Time: 20.148 ms   (BEFORE: Seq Scan+Sort 27.235 ms)
```

### 2.2 Real Wall-Clock SQL Latency on Local Postgres 18.3 (`127.0.0.1:5432`)

| Query / Store Method | Iters | Before (`21341d3`) min / p50 / p95 ms | After (`0dcfe6f`) min / p50 / p95 ms | Pass 3 (`edb1d77`) min / p50 / p95 ms |
|---|---:|---:|---:|---:|
| `OpsPGStore.CountOpsTables` | 30 | `6.00 / 8.39 / 10.34` | `1.24 / 2.08 / 2.90` (**4.03x**) | `1.21 / 2.04 / 2.98` |
| `ScoreboardSQL` (5 seq vs 1 batch) | 30 | `4.78 / 5.56 / 8.07` | `2.81 / 4.31 / 5.53` (**1.29x**) | *(same as `0dcfe6f`)* |
| `BulkInsertRecords_50` | 25 | `23.88 / 28.81 / 34.49` | `8.65 / 10.30 / 12.36` (**2.80x**) | `7.61 / 9.89 / 15.29` |
| `CreateFindings_50` | 25 | `26.37 / 29.09 / 33.60` | `8.98 / 12.99 / 14.97` (**2.24x**) | `8.64 / 10.67 / 13.54` |
| `PutPolicy_50` | 25 | `21.98 / 28.33 / 33.75` | `7.99 / 9.83 / 12.68` (**2.88x**) | `7.03 / 8.48 / 10.78` |
| `metrics.PostgresSource.Load` | 30 | `9.87 / 22.13 / 27.70` | `10.99 / 20.41 / 25.33` | `7.01 / 17.49 / 22.18` (**1.17x** vs `0dcfe6f`) |

### 2.3 Real Compiled `gatewayd` Binaries — Live `pg_stat_activity` & Authenticated HTTP Latency

| Metric | Before (`21341d3`) | After (`0dcfe6f`) | Delta |
|---|---:|---:|---:|
| `pg_stat_activity` at startup (idle) | **11** (`idle`) | **3** (`idle`) | **-72.7%** |
| `pg_stat_activity` after sequential load | **12** (`idle`) | **4** (`idle`) | **-66.7%** |
| `pg_stat_activity` during/post 16-way burst | **22** (`idle`) | **17** (`idle`) | **-22.7%** (bounded `<=25`) |
| Process RSS (startup / post-load) | `33.1 / 88.6 MB` | `30.4 / 93.6 MB` | `-2.7 / +5.0 MB` |
| `GET /api/v1/system/ops-status` (30x, 200 OK) | `p50 66.68 / p95 71.45 ms` | `p50 60.41 / p95 63.63 ms` | **`-6.27 ms (-9.4%)`** |
| `GET /api/v1/runs` (30x, 200 OK, `1.57 MB`) | `p50 153.91 / p95 168.93 ms` | `p50 156.37 / p95 214.44 ms` | Flat *(Pass 3 `edb1d77`: `627 KB`, `p50 101.37 / p95 113.14 ms`)* |
| `GET .../scoreboard` (30x, 200 OK) | `p50 63.03 / p95 67.36 ms` | `p50 62.28 / p95 70.98 ms` | `-0.75 ms (-1.2%, noise)` |
| `GET .../pr-cards` (30x, 200 OK, `33.5 KB`) | `p50 59.29 / p95 63.94 ms` | `p50 59.15 / p95 64.79 ms` | `-0.14 ms (flat)` |

**Root Cause of the ~55 ms HTTP GET Floor (`audit_ledger` verified directly in DB):**
```sql
SELECT action, count(*) FROM audit_ledger GROUP BY action;
-- GET /api/v1/system/ops-status                        | 74
-- GET /api/v1/workspaces/:ws/factories/:fid/pr-cards   | 74
-- GET /api/v1/runs                                     | 74
-- GET /api/v1/workspaces/:ws/factories/:fid/scoreboard | 74
```
`internal/audit/middleware.go:80-95` (`RecordMiddlewareFor`) synchronously executes `l.Append(ctx, ev)` (hash-chained Postgres `INSERT` + WAL fsync) on **every authenticated `GET` request** (F12 D5 design tradeoff). That ~55 ms synchronous write masks sub-10ms SQL read optimizations at the end-to-end HTTP layer.

### 2.4 Real Host Docker & Node-Daemon Measurements

```text
[Track 3A — Real Docker 29.10.2 `docker image inspect company/aegis-worker:v2.0`, 20 calls, edb1d77]
  Uncached 20 calls: total = 6,206.50 ms | mean = 310.32 ms | p50 = 298.97 ms | p95 = 372.39 ms (min 265.82, max 398.74)
  Cached   20 calls: total =   279.91 ms | underlying_docker_calls = 1 | first = 279.18 ms | next 19 mean = 0.0245 ms
  Speedup (20 calls): 22.17x | Misses NOT cached: miss1=false, miss2=false, underlying_calls=2

[Track 3B — Harness Verify Event-Loop Lag (300ms Node command, 15ms setInterval, 3 trials, exit_code=0)]
  Before (21341d3 sync):  884.94 / 858.30 / 843.33 ms | ticks = 0 / 0 / 0 (100% frozen)
  After  (0dcfe6f async): 697.01 / 676.67 / 689.00 ms | ticks = 43 / 42 / 43 | p95_lag = 1.44–2.57 ms | max_lag = 10.99–12.91 ms

[Track 3C — PR #84 event_outbox.mjs real disk spill (2,000 stalled sends, 301,780 bytes written)]
  Before (e11a80b): 2,521.24 ms
  After  (0dcfe6f):   953.67 ms (2.64x faster, -62.2%)
```

### 2.5 Real Combined Admin Console Builds (`pnpm run build`)

```text
Before (21341d3):
  dist/assets/index-wNCxusqq.js   898.98 kB | gzip: 237.69 kB  (1 JS chunk)

After (0dcfe6f — origin/main, PR #90 merged):
  dist/assets/index-CUfjPxA2.js         443.11 kB | gzip: 135.03 kB  (-50.71% raw / -43.19% gzip vs 21341d3)
  dist/assets/FactoryDetail-BBSn3xFa.js 135.01 kB | gzip:  31.84 kB
  dist/assets/System-DPlyEFac.js         49.60 kB | gzip:  12.65 kB
  dist/assets/Principals-Duc1iylP.js     35.15 kB | gzip:   8.85 kB
  (Total: 33 JS chunks; tsc=0, vitest 41/41 files 152/152 tests PASS, check:ui=0 violations)

Pass 3 branch (edb1d77 — branched from 8240585 BEFORE PR #90):
  dist/assets/index-DUmlaAfy.js         802.37 kB | gzip: 217.14 kB  (NO FactoryDetail chunk!)
  dist/assets/EvalTab--UDEAJh-.js        27.02 kB | gzip:   6.53 kB
  dist/assets/OperationsTab-CvzAfFTx.js  22.87 kB | gzip:   7.05 kB
  dist/assets/WorkersTab-Bsc53S6i.js     18.29 kB | gzip:   5.21 kB
  dist/assets/AutomationsTab-Oov36Yjd.js 16.84 kB | gzip:   4.95 kB
  dist/assets/DefinitionTab-CzKFgi9J.js  14.76 kB | gzip:   4.88 kB  (Total: 6 JS chunks, 99.78 kB split)
```

---

## 3. Discrepancies, Overclaims & Actionable Follow-Ups

1. **Bug/Regression in `0063` Index Usage (`factory_quality_routes.go`):** The optional-filter SQL pattern `WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2) ORDER BY created_at DESC LIMIT 50` causes PostgreSQL 18.3 (`plan_cache_mode=auto`) to switch `factory_pr_cards` to a **generic plan on Execution #6** that ignores `factory_id` and `created_at DESC` in `idx_factory_pr_cards_ws_factory_created`, performing a filter + quicksort (`5.837 ms` vs `2.670 ms` custom plan). **Fix:** Split `filterFID == ""` vs `filterFID != ""` into two explicit SQL queries in Go so `pgx` prepared statements always bind `(workspace_id, factory_id)` cleanly into the composite index.
2. **Dominant Unaddressed HTTP Read Bottleneck (`~55 ms` synchronous `audit.Append` on every `GET`):** While PRs #88/#89 cut SQL latency by up to 4.03x (`CountOpsTables`), every authenticated `GET` request still pays ~55 ms for a synchronous `audit_ledger` WAL-fsync commit. Unless F12 D5 policy explicitly requires synchronous hash-chained persistence for read-only polling endpoints (`/api/v1/runs`, `/api/v1/system/ops-status`, `/scoreboard`, `/pr-cards`), read-only telemetry endpoints will remain floored at ~60 ms regardless of further read-SQL tuning.
3. **Stale Baseline & Cross-Branch Subtraction in Author FE Reports:**
   - PR #90 report cited `~730 KB -> 443.11 KB (-39.3%)` from an outdated Pass 1 baseline; the true `21341d3 -> 0dcfe6f` reduction is `898.98 KB -> 443.11 KB (-50.71% raw, -43.19% gzip)`.
   - PR #91 report (`edb1d77`) claimed `-73.6% off FactoryDetail` by subtracting `99.8 KB` from PR #90's `135.5 KB` across two unmerged branches; PR #91 must be rebased onto `0dcfe6f` and re-measured on the combined build before claiming final `FactoryDetail-*.js` size.
4. **Structural RTT Multipliers vs Loopback Wall-Clock Reality:** Author claims of `"5 -> 1 RTT"` (`Scoreboard`) and `"12 -> 2 RTTs (~6x)"` (`metrics.PostgresSource.Load`) are structurally accurate, but on local loopback Postgres they translate to **1.29x** and **1.17x** wall-clock p50 gains respectively (real multi-x wall-clock wins materialize over remote/WAN/Tailscale DB links with >= 2 ms RTT).
5. **`idx_capabilities_subject_created_at` (`0059`):** Unused by Postgres planner at 500 rows / 20 rows per subject (`ListBySubject` has no `LIMIT`, so pre-existing `capabilities_subject_idx` + in-memory sort won). Adding a `LIMIT` or larger per-subject cardinality is required for that index to be selected.

---

## 4. Cleanup Verification
- Temporary `gatewayd-before.exe`, `gatewayd-after.exe`, and `gatewayd-pass3.exe` stopped cleanly (0 running processes).
- Throwaway Postgres DB `aegis_live_verify_20261228` dropped with `DROP DATABASE IF EXISTS ... WITH (FORCE)` (0 remaining `aegis_live_verify*` DBs).
- Detached worktrees (`before`, `after`, `pass3`) removed and pruned (`git worktree prune`), `$env:TEMP\aegis-lv` deleted.
- Zero production code, test files, or migrations modified in `c:\AEGIS`.
