---
agent: live-verifier
timestamp: "2026-12-28T20:55:00+07:00"
date: "2026-12-28"
title: "Independent Live Verification: PR #92 (PG 18.3 Generic-Plan Fix) & Combined Admin Console Build (00f2fe7)"
scope: "PostgreSQL 18.3 Execution #1..#40 prepared-statement verification (PR #92 9f2836b vs 00f2fe7) + real combined Vite build on origin/main (00f2fe7: PR #90 + PR #91)"
status: "verified"
pr: "91, 92"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/92"
branch: "00f2fe7 -> 9f2836b (DB) | 21341d3 -> 0dcfe6f -> 00f2fe7 (FE)"
commit: "9f2836b"
summary: "Independent live verification of PR #92 (PG 18.3 generic-plan fix) & combined 00f2fe7 Vite build: 5 VERIFIED_LIVE, 2 PARTIAL_DIFFERENCE, 0 UNVERIFIED, 0 REGRESSION_OR_FALSE; PR #92 eliminates 10.8x–10.9x Exec #6+ generic-plan poisoning across all 4 0063 tables (-85.3% to -98.9% buffers), workspace-wide branch remains ~78–176ms sort-bound without (ws, ts) indexes, and combined FactoryDetail cut is -72.26% raw (-67.59% gzip) vs -73.6% estimated."
---

# AEGIS Independent Live Verification Report: PR #92 & Combined Admin Console Build (`00f2fe7`)

- **Agent / Role:** `live-verifier` (independent adversarial QA & performance verification — zero production code modified)
- **Timestamp:** `2026-12-28T20:55:00+07:00`
- **Commits Verified:**
  - **Item 1 (PostgreSQL 18.3 Prepared Statements):** `origin/main` (`00f2fe7`, Before) vs PR #92 (`9f2836b`, `origin/perf/fix-0063-generic-plan`, After)
  - **Item 2 (Combined Admin Console Build):** `21341d3` (pre-PR #90 baseline) -> `0dcfe6f` (PR #90) -> **`00f2fe7` (`origin/main`, combined PR #90 + PR #91)**
- **Live Test Infrastructure (Real Services on This Host):**
  - **PostgreSQL:** Local `PostgreSQL 18.3 on x86_64-windows, compiled by msvc-19.44.35222, 64-bit` (`127.0.0.1:5432`), default `plan_cache_mode = auto`, throwaway DB `aegis_live_verify_pr92`, all 59 migrations (`0005`..`0063`, 103 tables) from `00f2fe7` applied cleanly in `7.93s`.
  - **Seeded Dataset (Realistic Multi-Tenant Skew + `VACUUM ANALYZE`):** `5,000` rows in each of `factory_pr_cards`, `factory_risk_assessments`, `factory_post_merge_watches`, and `factory_pull_requests` (`20,000` rows total) across 5 workspaces (`ws_hot` = 60% / `3,000` rows across 10 skewed factories: `fac_01` = `888` rows, `fac_02` = `600`, `fac_03` = `450`, `fac_04` = `300`, `fac_05`..`fac_10` = ~`120` each; `ws_2` = `750`, `ws_3` = `500`, `ws_4` = `500`, `ws_5` = `250` with `50` rows/factory), timestamps interleaved over 90 days.
  - **Frontend Toolchain:** Detached worktree at `00f2fe7`, Node `v24.13.1`, pnpm `v10.30.3`, Vite `v5.4.21`, TypeScript `5.9.3`, Vitest `v2.1.9`.

---

## 1. Claimed vs Live-Verified Scorecard

| # | PR / SHA | Item | Author Claim | Live-Verified Measurement (Before -> After) | Verdict |
|---|---|---|---|---|---|
| 1 | `#92` (`00f2fe7 -> 9f2836b`) | `factory_pr_cards` (`LIMIT 50`) Exec #6+ generic-plan fix | Splitting `($2 = '' OR factory_id = $2)` into explicit `WHERE workspace_id = $1 AND factory_id = $2` prevents PG generic-plan index bypass on Exec #6+. | **Mixed-traffic pool (`plan_cache_mode=auto`, 5 ws-wide polls -> 35 `fac_01` calls):** Before (`custom=5, generic=35` poisoned): `Limit -> Sort -> Bitmap Heap Scan` (`workspace_id=$1` only, `2,112` rows filtered), **`402` buffers**, Exec #6 = **`28.256 ms`**, Post-cache #11..#40 **`p50 27.350 ms / p95 30.963 ms`**. After PR #92 (`q_fid` isolated): `Limit -> Index Scan (idx_factory_pr_cards_ws_factory_created)`, **`10` buffers (-97.5%)**, `q_fid #6` = **`2.418 ms`**, Post-cache 30x **`p50 2.534 ms` (10.79x faster, -90.7%) / `p95 3.412 ms` (-89.0%)**. Under `force_generic_plan`: `28.329 ms (405 bufs) -> 2.623 ms (10 bufs)` (**10.80x**). Sparse tenant `ws_5/fac_01`: Before stuck at `custom=40, generic=0`; After cleanly caches generic `Index Scan` (`custom=5, generic=35`, `p50 2.427 ms`). | **`VERIFIED_LIVE`** |
| 2 | `#92` (`00f2fe7 -> 9f2836b`) | `factory_risk_assessments` (`LIMIT 50`) Exec #6+ generic-plan fix | Prevents PG generic-plan index bypass on `idx_factory_risk_assessments_ws_factory_created`. | **Mixed-traffic pool (`plan_cache_mode=auto`):** Before (`custom=5, generic=35` poisoned): `Limit -> Sort -> Index Scan` (`workspace_id=$1` only, `2,112` rows filtered), **`558` buffers**, Exec #6 = **`27.378 ms`**, Post-cache #11..#40 **`p50 25.982 ms / p95 32.631 ms`**. After PR #92: `Limit -> Index Scan (idx_factory_risk_assessments_ws_factory_created)`, **`6` buffers (-98.9%)**, `q_fid #6` = **`2.205 ms`**, Post-cache 30x **`p50 2.409 ms` (10.79x faster, -90.7%) / `p95 3.417 ms` (-89.5%)**. Under `force_generic_plan`: `27.090 ms (561 bufs) -> 2.635 ms (6 bufs)` (**10.28x**). Sparse `ws_5/fac_01`: Before `custom=40, generic=0` -> After `custom=5, generic=35` (`p50 2.306 ms`). | **`VERIFIED_LIVE`** |
| 3 | `#92` (`00f2fe7 -> 9f2836b`) | `factory_post_merge_watches` (`LIMIT 50`) Exec #6+ generic-plan fix | Prevents PG generic-plan index bypass on `idx_post_merge_watches_ws_factory_started`. | **Mixed-traffic pool (`plan_cache_mode=auto`):** Before (`custom=5, generic=35` poisoned): `Limit -> Sort -> Bitmap Heap Scan` (`workspace_id=$1` only, `2,112` rows filtered), **`302` buffers**, Exec #6 = **`26.215 ms`**, Post-cache #11..#40 **`p50 26.796 ms / p95 29.797 ms`**. After PR #92: `Limit -> Index Scan (idx_post_merge_watches_ws_factory_started)`, **`8` buffers (-97.4%)**, `q_fid #6` = **`2.888 ms`**, Post-cache 30x **`p50 2.459 ms` (10.90x faster, -90.8%) / `p95 2.921 ms` (-90.2%)**. Under `force_generic_plan`: `28.144 ms (305 bufs) -> 2.411 ms (8 bufs)` (**11.67x**). Sparse `ws_5/fac_01`: Before `custom=40, generic=0` -> After `custom=5, generic=35` (`p50 2.364 ms`). | **`VERIFIED_LIVE`** |
| 4 | `#92` (`00f2fe7 -> 9f2836b`) | `factory_pull_requests` (`LIMIT 2000`) Exec #6+ generic-plan fix | Prevents PG generic-plan index bypass on `idx_factory_pull_requests_ws_factory_opened`. | **Mixed-traffic pool (`plan_cache_mode=auto`, poisoned after just 2 ws-wide calls!):** Before (`custom=5, generic=35` poisoned): `Limit -> Sort -> Index Scan` (`workspace_id=$1` only, `2,112` rows filtered), **`645` buffers**, Exec #6 = **`66.176 ms`** (2-poll mix: `68.521 ms`), Post-cache #11..#40 **`p50 64.344 ms / p95 73.189 ms`** (2-poll mix: `65.667 / 76.671 ms`). After PR #92 (`custom=5, generic=30` clean generic plan!): `Limit -> Index Scan ((workspace_id = $1) AND (factory_id = $2))`, **`95` buffers (-85.3%)**, `q_fid #6` = **`39.906 ms`**, Post-cache 30x **`p50 40.521 ms` (1.59x faster, -37.0%) / `p95 48.334 ms` (-34.0%)**. Even on pure `ws_hot/fac_01` traffic, Before stayed `custom=40, generic=0` (re-planning every call) while After switched cleanly to `custom=5, generic=35` (`p50 40.884 ms`). | **`VERIFIED_LIVE`** |
| 5 | `#92` (`00f2fe7 -> 9f2836b`) | PR #92 workspace-wide branch (`filterFID == ""`, `WHERE workspace_id = $1`) | Explicit workspace-only SQL without `OR` fallback (isolates workspace-wide queries from factory-scoped prepared statements). | **Isolation verified; full-workspace sort remains:** On Exec #6+ (`custom=5, generic=35`), all 4 tables use `Index Cond: (workspace_id = $1)` on `0063` indexes without `($2='' OR ...)` filter, **but still scan all 3,000 `ws_hot` rows + Sort** because no `(workspace_id, <ts> DESC)` index exists: `pr_cards` **`402` bufs, `p50 81.172 ms`** (vs Before `81.874 ms`); `risk` **`558` bufs, `p50 83.760 ms`** (vs `85.079 ms`); `watches` **`302` bufs, `p50 78.675 ms`** (vs `82.618 ms`); `pull_requests` **`645` bufs, `p50 175.966 ms`** (vs `169.389 ms`). Isolation benefit is real; workspace-wide query latency itself is flat (~±4%). | **`PARTIAL_DIFFERENCE`** |
| 6 | `#90 + #91` (`00f2fe7`) | Combined Admin Console `index-*.js` entry bundle & gates | Entry bundle remains split via PR #90 (`443.11 kB` / `135.03 kB` gzip) with all TS/Vitest/UI checks green. | **Real combined `pnpm run build` on `00f2fe7`:** `index-BiB-2og2.js` = **`443.06 kB` raw (`135.03 kB` gzip)** across **39 JS chunks** (`-50.72%` raw / `-43.19%` gzip vs `21341d3`'s `898.98 / 237.69 kB`; `-0.05 kB` raw / `0.00 kB` gzip vs `0dcfe6f`'s `443.11 / 135.03 kB`). `tsc --noEmit` PASS, `vitest` **41/41 files (152/152 tests) PASS**, `check:ui` **PASS (0 violations)**. | **`VERIFIED_LIVE`** |
| 7 | `#91` (`0dcfe6f -> 00f2fe7`) | Combined `FactoryDetail-*.js` lazy tab splitting (5 tabs) | `-73.6%` (`-99.8 KB`) off initial `FactoryDetail` chunk (`135.5 KB`). | **Real combined `vite build` on `00f2fe7`:** `FactoryDetail-DWERsiHl.js` = **`37.45 kB` raw (`10.32 kB` gzip)** vs `0dcfe6f`'s `135.01 kB` raw (`31.84 kB` gzip). **Actual cut: `-97.56 kB` (`-72.26%` raw) and `-21.52 kB` (`-67.59%` gzip)** — **1.34 pp less** than the `-73.6%` cross-branch subtraction estimate because the 5 lazy tab chunks sum to `100.88 kB` (`29.11 kB` gzip) with `+3.32 kB` Rollup dynamic-import/chunk overhead. | **`PARTIAL_DIFFERENCE`** |

**Overall Tally:** **5 `VERIFIED_LIVE`**, **2 `PARTIAL_DIFFERENCE`**, **0 `UNVERIFIED`**, **0 `REGRESSION_OR_FALSE`**.

---

## 2. Detailed Live Measurements & Raw Evidence

### 2.1 PostgreSQL 18.3 Prepared-Statement Analysis (`aegis_live_verify_pr92`, `plan_cache_mode = auto`)

#### Why Mixed-Traffic Poisoning Happens in Production (`pgxpool`)
In `gatewayd`, `pgxpool` caches one PostgreSQL prepared statement per distinct SQL string per connection. Under default `plan_cache_mode = auto`:
1. PostgreSQL builds custom plans for Executions `#1..#5` and records their average cost.
2. On Execution `#6`, PostgreSQL compares the **generic plan cost** against `avg_custom_cost`.
3. With the old SQL (`WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2)`):
   - The generic plan **cannot** push `factory_id = $2` into the composite `0063` index because `$2` might be `''`. It must scan **all** rows matching `workspace_id = $1`, apply `Filter: (($2 = ''::text) OR (factory_id = $2))`, and run an explicit `Sort`.
   - When a connection serves workspace-wide default-view calls (`$2 = ''`, cost ~200–565) during its first 5 executions — **as few as 2 calls for `factory_pull_requests` and 5 calls for all 4 tables** — `avg_custom_cost` exceeds `generic_cost`.
   - From Execution `#6` onward, PostgreSQL locks that prepared statement into the broken generic plan (`custom=5, generic=35`), permanently degrading every subsequent factory-scoped query on that connection by **1.59x to 10.90x** (`6.8x` to `93x` more buffer hits!).
   - Conversely, on pure factory-scoped connections for sparse tenants (`ws_5/fac_01`, 50 rows), Before stayed trapped at `custom=40, generic=0` (re-planning on every call) while PR #92 cleanly cached the optimal generic `Index Scan` (`custom=5, generic=35`).

#### Summary Table: Mixed-Traffic Pool (`plan_cache_mode = auto`, 5 ws-wide polls -> 35 `ws_hot`/`fac_01` calls)

| Table (`0063` Index) | Variant | `pg_prepared_statements` (`custom / generic`) | Exec #6 Plan Node | Shared Buffers | Exec #6 (ms) | Post-Cache 30x `p50 / p95` (ms) | Speedup (`p50`) & Buffer Cut |
|---|---|---:|---|---:|---:|---:|---|
| `factory_pr_cards` (`LIMIT 50`) | **Before (`00f2fe7`)** | `5 / 35` | `Limit -> Sort -> Bitmap Heap Scan [removed:2112] -> Bitmap Index Scan (ws=$1)` | `402` | `28.256` | `27.350 / 30.963` | — |
| `factory_pr_cards` (`LIMIT 50`) | **After PR #92 (`9f2836b`)** | `q_fid: 35 / 0` | `Limit -> Index Scan (ws AND fid)` | **`10`** | **`2.418`** | **`2.534 / 3.412`** | **10.79x (`-90.7%`), `-97.5%` bufs** |
| `factory_risk_assessments` (`LIMIT 50`) | **Before (`00f2fe7`)** | `5 / 35` | `Limit -> Sort -> Index Scan (ws=$1) [removed:2112]` | `558` | `27.378` | `25.982 / 32.631` | — |
| `factory_risk_assessments` (`LIMIT 50`) | **After PR #92 (`9f2836b`)** | `q_fid: 35 / 0` | `Limit -> Index Scan (ws AND fid)` | **`6`** | **`2.205`** | **`2.409 / 3.417`** | **10.79x (`-90.7%`), `-98.9%` bufs** |
| `factory_post_merge_watches` (`LIMIT 50`) | **Before (`00f2fe7`)** | `5 / 35` | `Limit -> Sort -> Bitmap Heap Scan [removed:2112] -> Bitmap Index Scan (ws=$1)` | `302` | `26.215` | `26.796 / 29.797` | — |
| `factory_post_merge_watches` (`LIMIT 50`) | **After PR #92 (`9f2836b`)** | `q_fid: 35 / 0` | `Limit -> Index Scan (ws AND fid)` | **`8`** | **`2.888`** | **`2.459 / 2.921`** | **10.90x (`-90.8%`), `-97.4%` bufs** |
| `factory_pull_requests` (`LIMIT 2000`) | **Before (`00f2fe7`)** | `5 / 35` | `Limit -> Sort -> Index Scan (ws=$1) [removed:2112]` | `645` | `66.176` | `64.344 / 73.189` | — |
| `factory_pull_requests` (`LIMIT 2000`) | **After PR #92 (`9f2836b`)** | `q_fid: 5 / 30` | `Limit -> Index Scan ((ws=$1) AND (fid=$2))` | **`95`** | **`39.906`** | **`40.521 / 48.334`** | **1.59x (`-37.0%`), `-85.3%` bufs** |

*(Note: For `factory_pull_requests`, as few as **2** workspace-wide calls in Exec #1..#5 already triggered generic-plan poisoning on Before: Exec #3 custom = `40.047 ms` / `95` bufs -> Exec #6 poisoned = `68.521 ms` / `645` bufs, `#11..#40 p50 = 65.667 ms / p95 = 76.671 ms`, vs After PR #92 `p50 = 42.146 ms / p95 = 48.315 ms`, `95` bufs.)*

#### Summary Table: Pure Factory-Scoped Calls (`plan_cache_mode = auto`, Exec #1..#40, NO ws-wide calls)

| Table | Tenant (`rows`) | Before (`00f2fe7`) `custom/gen`, bufs, E1 / E6 / 30x `p50` | After PR #92 (`9f2836b`) `custom/gen`, bufs, E1 / E6 / 30x `p50` |
|---|---|---|---|
| `factory_pr_cards` | `ws_hot/fac_01` (`888`) | `40/0`, `10` bufs, `2.972 / 2.927 / 2.504 ms` | `40/0`, `10` bufs, `2.785 / 2.304 / 2.422 ms` |
| `factory_pr_cards` | `ws_5/fac_01` (`50`) | `40/0`, `52` bufs, `3.244 / 2.187 / 2.402 ms` | **`5/35` (generic `Index Scan`)**, `52` bufs, `2.960 / 2.559 / 2.427 ms` |
| `factory_risk_assessments` | `ws_hot/fac_01` (`888`) | `40/0`, `6` bufs, `2.636 / 2.436 / 2.348 ms` | `40/0`, `6` bufs, `2.240 / 3.076 / 2.547 ms` |
| `factory_risk_assessments` | `ws_5/fac_01` (`50`) | `40/0`, `52` bufs, `2.629 / 2.414 / 2.418 ms` | **`5/35` (generic `Index Scan`)**, `52` bufs, `2.780 / 2.943 / 2.306 ms` |
| `factory_post_merge_watches` | `ws_hot/fac_01` (`888`) | `40/0`, `8` bufs, `2.618 / 2.957 / 2.632 ms` | `40/0`, `8` bufs, `2.388 / 2.146 / 2.488 ms` |
| `factory_post_merge_watches` | `ws_5/fac_01` (`50`) | `40/0`, `52` bufs, `3.016 / 2.458 / 2.491 ms` | **`5/35` (generic `Index Scan`)**, `52` bufs, `2.819 / 3.388 / 2.364 ms` |
| `factory_pull_requests` | `ws_hot/fac_01` (`888`) | `40/0`, `95` bufs, `41.041 / 47.518 / 42.325 ms` | **`5/35` (generic `Index Scan`)**, `95` bufs, `45.719 / 45.433 / 40.884 ms` |
| `factory_pull_requests` | `ws_5/fac_01` (`50`) | `40/0`, `52` bufs, `2.932 / 7.647 / 2.465 ms` | **`5/35` (generic `Index Scan`)**, `52` bufs, `3.954 / 2.330 / 2.567 ms` |

#### Summary Table: Workspace-Wide Branch (`filterFID == ""` on `ws_hot`, 3,000 rows, `plan_cache_mode = auto`)

| Table | Before (`$2 = ''`, `custom=5, gen=35`) Exec #1 -> Exec #6 -> 30x `p50 / p95` | After PR #92 (`WHERE workspace_id = $1`, `custom=5, gen=35`) Exec #1 -> Exec #6 -> 30x `p50 / p95` | Exec #6+ Plan (After PR #92) |
|---|---|---|---|
| `factory_pr_cards` | `90.816` (`558`b) -> `75.229` (`402`b) -> `81.874 / 88.366 ms` | `84.297` (`558`b) -> `75.970` (`402`b) -> `81.172 / 93.098 ms` | `Limit -> Sort -> Bitmap Heap Scan -> Bitmap Index Scan (workspace_id = $1)` |
| `factory_risk_assessments` | `87.757` (`146`b) -> `92.261` (`558`b) -> `85.079 / 95.232 ms` | `83.044` (`146`b) -> `85.513` (`558`b) -> `83.760 / 96.979 ms` | `Limit -> Sort -> Index Scan (workspace_id = $1)` |
| `factory_post_merge_watches` | `81.016` (`388`b) -> `86.500` (`302`b) -> `82.618 / 92.029 ms` | `78.325` (`388`b) -> `76.307` (`302`b) -> `78.675 / 86.803 ms` | `Limit -> Sort -> Bitmap Heap Scan -> Bitmap Index Scan (workspace_id = $1)` |
| `factory_pull_requests` | `167.921` (`203`b) -> `184.104` (`645`b) -> `169.389 / 181.935 ms` | `164.535` (`203`b) -> `179.461` (`645`b) -> `175.966 / 188.804 ms` | `Limit -> Sort -> Index Scan (workspace_id = $1)` |

#### Raw `EXPLAIN (ANALYZE, BUFFERS)` Excerpts (Generic Plans, `ws_hot` / `fac_01`)

```text
>>> factory_pr_cards BEFORE (generic plan, fac_01) <<<
Limit  (cost=565.94..566.07 rows=50 width=777) (actual time=25.986..27.620 rows=50.00 loops=1)
  Buffers: shared hit=405
  ->  Sort  (cost=565.94..566.21 rows=105 width=777) (actual time=25.949..26.512 rows=50.00 loops=1)
        Sort Key: created_at DESC
        Sort Method: top-N heapsort  Memory: 126kB
        ->  Bitmap Heap Scan on factory_pr_cards  (actual time=0.712..15.278 rows=888.00 loops=1)
              Recheck Cond: (workspace_id = $1)
              Filter: (($2 = ''::text) OR (factory_id = $2))
              Rows Removed by Filter: 2112
              Buffers: shared hit=402
              ->  Bitmap Index Scan on idx_factory_pr_cards_ws_factory_created
                    Index Cond: (workspace_id = $1)
Execution Time: 28.329 ms

>>> factory_pr_cards AFTER PR#92 (generic plan, fac_01) <<<
Limit  (cost=0.28..48.58 rows=50 width=777) (actual time=0.130..1.928 rows=50.00 loops=1)
  Buffers: shared hit=10
  ->  Index Scan using idx_factory_pr_cards_ws_factory_created on factory_pr_cards
        Index Cond: ((workspace_id = $1) AND (factory_id = $2))
        Buffers: shared hit=10
Execution Time: 2.623 ms

>>> factory_risk_assessments BEFORE vs AFTER PR#92 (generic plan, fac_01) <<<
BEFORE: Limit -> Sort (top-N heapsort 37kB) -> Index Scan on idx_factory_risk_assessments_ws_factory_created
        Index Cond: (workspace_id = $1), Filter: (($2 = ''::text) OR (factory_id = $2)), Rows Removed: 2112
        Buffers: shared hit=561 | Execution Time: 27.090 ms
AFTER : Limit -> Index Scan on idx_factory_risk_assessments_ws_factory_created
        Index Cond: ((workspace_id = $1) AND (factory_id = $2))
        Buffers: shared hit=6   | Execution Time: 2.635 ms

>>> factory_post_merge_watches BEFORE vs AFTER PR#92 (generic plan, fac_01) <<<
BEFORE: Limit -> Sort (top-N heapsort 126kB) -> Bitmap Heap Scan (Filter: $2='' OR factory_id=$2, Rows Removed: 2112)
        -> Bitmap Index Scan on idx_post_merge_watches_ws_factory_started (Index Cond: workspace_id = $1)
        Buffers: shared hit=305 | Execution Time: 28.144 ms
AFTER : Limit -> Index Scan on idx_post_merge_watches_ws_factory_started
        Index Cond: ((workspace_id = $1) AND (factory_id = $2))
        Buffers: shared hit=8   | Execution Time: 2.411 ms

>>> factory_pull_requests BEFORE vs AFTER PR#92 (generic plan, fac_01, LIMIT 2000) <<<
BEFORE: Limit -> Sort (quicksort 232kB) -> Index Scan on idx_factory_pull_requests_ws_factory_opened
        Index Cond: (workspace_id = $1), Filter: (($2 = ''::text) OR (factory_id = $2)), Rows Removed: 2112
        Buffers: shared hit=648 | Execution Time: 64.111 ms
AFTER : Limit -> Index Scan on idx_factory_pull_requests_ws_factory_opened
        Index Cond: ((workspace_id = $1) AND (factory_id = $2))
        Buffers: shared hit=95  | Execution Time: 40.400 ms
```

---

### 2.2 Real Combined Admin Console Build (`origin/main` `00f2fe7`: PR #90 + PR #91)

#### Bundle Progression Across Commits (All Real Live `vite build` Runs)

| Chunk / Metric | `21341d3` (Pre-PR #90) | `0dcfe6f` (PR #90 Only) | **`00f2fe7` (Combined PR #90 + #91)** | Delta (`0dcfe6f -> 00f2fe7`) | Delta (`21341d3 -> 00f2fe7`) |
|---|---:|---:|---:|---:|---:|
| `index-*.js` (raw / gzip) | `898.98 / 237.69 kB` | `443.11 / 135.03 kB` | **`443.06 / 135.03 kB`** | `-0.05 kB / 0.00 kB` | **`-50.72% / -43.19%`** |
| `FactoryDetail-*.js` (raw / gzip) | *(inlined in `index`)* | `135.01 / 31.84 kB` | **`37.45 / 10.32 kB`** | **`-97.56 kB (-72.26%) / -21.52 kB (-67.59%)`** | — |
| `EvalTab-*.js` (lazy tab) | — | *(inlined in `FactoryDetail`)* | **`27.17 / 6.60 kB`** | new lazy chunk | — |
| `OperationsTab-*.js` (lazy tab) | — | *(inlined in `FactoryDetail`)* | **`23.19 / 7.19 kB`** | new lazy chunk | — |
| `WorkersTab-*.js` (lazy tab) | — | *(inlined in `FactoryDetail`)* | **`18.53 / 5.31 kB`** | new lazy chunk | — |
| `AutomationsTab-*.js` (lazy tab) | — | *(inlined in `FactoryDetail`)* | **`17.03 / 5.04 kB`** | new lazy chunk | — |
| `DefinitionTab-*.js` (lazy tab) | — | *(inlined in `FactoryDetail`)* | **`14.96 / 4.97 kB`** | new lazy chunk | — |
| Sum of 5 lazy tab chunks | — | — | **`100.88 / 29.11 kB`** | — | — |
| Total JS chunks (`dist/assets/*.js`) | `1` | `33` | **`39`** | `+6` chunks | `+38` chunks |

#### Raw Verification Output Excerpt (`00f2fe7`, `$env:TEMP\aegis-lv-vite-00f2fe7\admin-console`)

```text
=== TSC ===
(exit 0, 0 errors)

=== VITEST ===
 Test Files  41 passed (41)
      Tests  152 passed (152)
   Duration  39.29s

=== CHECK:UI ===
check:ui OK (0 hex literal violations in TSX/TS)

=== VITE BUILD ===
vite v5.4.21 building for production...
✓ 233 modules transformed.
dist/index.html                                 0.49 kB │ gzip:   0.32 kB
dist/assets/index-aVfYnu87.css                 28.83 kB │ gzip:   6.23 kB
...
dist/assets/DefinitionTab-xAwqVYzz.js          14.96 kB │ gzip:   4.97 kB │ map:    44.37 kB
dist/assets/AutomationsTab-B85pnEyy.js         17.03 kB │ gzip:   5.04 kB │ map:    47.98 kB
dist/assets/WorkersTab-O26Kb101.js             18.53 kB │ gzip:   5.31 kB │ map:    54.96 kB
dist/assets/OperationsTab-CoGj7du0.js          23.19 kB │ gzip:   7.19 kB │ map:    72.30 kB
dist/assets/EvalTab-BIkoy0nL.js                27.17 kB │ gzip:   6.60 kB │ map:    77.27 kB
dist/assets/FactoryDetail-DWERsiHl.js          37.45 kB │ gzip:  10.32 kB │ map:    99.73 kB
dist/assets/System-Bi2me2JW.js                 49.60 kB │ gzip:  12.65 kB │ map:   137.66 kB
dist/assets/index-BiB-2og2.js                 443.06 kB │ gzip: 135.03 kB │ map: 1,534.77 kB
✓ built in 9.89s  (Total JS chunks in dist/assets/*.js: 39)
```

---

## 3. Discrepancies, Overclaims & Follow-Ups

1. **Workspace-Wide Default View (`fid="default"` / `filterFID == ""`) Still Scans & Sorts the Entire Workspace:** PR #92 cleanly isolates workspace-wide prepared statements so they can **never poison** factory-scoped statements (preventing the 10.8x–10.9x Exec #6+ regression), **but** the workspace-wide queries themselves (`WHERE workspace_id = $1 ORDER BY <ts> DESC LIMIT 50/2000`) still scan all 3,000 workspace rows and run a top-N `Sort` (`78.675–175.966 ms`, `302–645` buffers) because migration `0063` only indexes `(workspace_id, factory_id, <ts> DESC)`. If workspace-wide quality views become a hot polling path, a future migration adding `(workspace_id, <ts> DESC)` indexes would drop those from `~80–176 ms` to `~2–40 ms`.
2. **Correction of PR #91's `-73.6%` (`-99.8 KB`) `FactoryDetail` Estimate:** Measuring the real combined build at `00f2fe7` confirms `FactoryDetail-*.js` dropped from `135.01 kB` (`31.84 kB` gzip) on `0dcfe6f` to **`37.45 kB` (`10.32 kB` gzip)** — an exact reduction of **`-72.26%` raw (`-97.56 kB`)** and **`-67.59%` gzip (`-21.52 kB`)** (1.34 percentage points less than the `-73.6%` cross-branch subtraction estimate due to Rollup chunk-splitting overhead across the 5 lazy tabs totaling `100.88 kB`).

---

## 4. Cleanup Verification
- Dropped throwaway PostgreSQL 18.3 DB `aegis_live_verify_pr92` with `DROP DATABASE IF EXISTS aegis_live_verify_pr92 WITH (FORCE)` (`0` remaining `aegis_live_verify*` DBs verified via `pg_database`).
- Removed temporary detached worktree `$env:TEMP\aegis-lv-vite-00f2fe7` and temp directory `$env:TEMP\aegis-lv-pr92`, ran `git -C c:\AEGIS worktree prune` (`git worktree list` shows only `C:/AEGIS`).
- Zero production code, test files, or migrations modified in `c:\AEGIS`.
