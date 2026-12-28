---
name: live-verifier
description: >-
  Use this skill to independently verify claims, benchmarks, security fixes,
  and dead-code PRs on the real live AEGIS stack (real PostgreSQL EXPLAIN
  ANALYZE + pg_stat_activity, live gatewayd binaries, real Docker/Node timing,
  and real Admin Console builds) without modifying production code.
---

# AEGIS Independent Live Verification Playbook

## 1. Separation of Duties Principle

The authoring agent (`dead-code-cleaner`, `security-reviewer`, or `perf-bottleneck-reviewer`) **must never be the final validator of its own live impact**. `live-verifier` runs independently against **Before (`<base_sha>`)** and **After (`<head_sha>`)** on real services and publishes an unvarnished **Claimed vs Live-Verified Scorecard**.

## 2. Live Verification Protocols by Layer

### A. PostgreSQL & SQL Optimizations (Real Postgres Required)
1. Create a throwaway database on the local PostgreSQL instance (e.g., `aegis_live_verify_<ts>` — NEVER mutate the user's primary `aegis` DB).
2. Apply migrations (`db/migrations/0005`..latest) cleanly.
3. Seed realistic dataset volumes (e.g., `5,000` rows in `run_state`, `2,000` in `factory_pull_requests`, `1,000` in `work_items`, `500` each in `factory_pr_cards`, `factory_risk_assessments`, `factory_post_merge_watches`, `auth_event_journal`, `node_machine_metrics`). Run `ANALYZE` so the Postgres planner has real statistics!
4. Verify **Before vs After**:
   - **Query Plans:** Run `EXPLAIN (ANALYZE, BUFFERS)` BEFORE adding new indexes vs AFTER adding `0059`/`0063` (confirm `Seq Scan` -> `Index Scan` / `Index Only Scan`, shared hit/read buffers, actual execution time in `ms`).
   - **Batched vs Sequential SQL:** Measure real wall-clock `p50`/`p95` (`ms`) across 20–50 iterations against real Postgres for `CountOpsTables`, `Scoreboard`, `metrics.PostgresSource.Load`, `BulkInsertRecords`, `CreateFindings`, `PutPolicy`, `CloneRecords`, `ListAll`.
   - **Connection Pool Count (`pg_stat_activity`):** Build and launch real **Before** and **After** `gatewayd` binaries against the throwaway DB (on an ephemeral port), send identical traffic, and query:
     `SELECT count(*), state FROM pg_stat_activity WHERE datname = '<verify_db>' GROUP BY state;`
5. Always `DROP DATABASE IF EXISTS <verify_db> WITH (FORCE);` in `finally`.

### B. Live HTTP / Gateway / Go Micro & Integration Benchmarks
1. Hit live **Before** vs **After** `gatewayd` HTTP endpoints (with `AEGIS_DEV_AUTH=1` on loopback only, ephemeral port) and record real `p50`, `p95`, `p99` (`ms`), status codes, and process RSS / goroutine counts.
2. Re-run Go benchmarks (`go test -bench=. -benchmem -count=3`) independently on both commits if microbenchmark gains were claimed.

### C. Node-Daemon & Real Host Docker Timing
1. Measure **real** `docker image inspect <worker-image>` latency across 20 consecutive invocations uncached vs `createCachedImageProbe` cached (record actual `ms` per call on this host).
2. Measure **real** event-loop timer jitter (`setInterval` 15ms ticks + max tick lag in `ms`) during synchronous `runHarnessVerify` vs async `runHarnessVerifyAsync`.
3. Measure **real** `event_outbox` disk throughput on local storage.

### D. Admin Console Real Build & Bundle Measurement
1. Run `pnpm --dir admin-console run build` on **Before** and **After** commits (using the ACTUAL combined commit, never subtracting numbers across unrelated branches!).
2. Record exact raw KB and gzip KB of `index-*.js`, `FactoryDetail-*.js`, and lazy route/tab chunks.
3. Run `pnpm --dir admin-console exec tsc --noEmit`, `pnpm --dir admin-console test`, and `pnpm --dir admin-console run check:ui`.

### E. Security Fix Independent Reproduction
1. Confirm attack payload succeeds (or fails open) on **Before**.
2. Confirm exact same payload fails closed with expected status code & zero side effects on **After**.

## 3. Mandatory Independent Report Archiving

Every verification run MUST write its report to:
`docs/agent-reports/live-verifier/<YYYY-MM-DD>_<HHMM>_<slug>.md`
with YAML frontmatter:
```yaml
---
agent: live-verifier
timestamp: "YYYY-MM-DDTHH:MM:SS+07:00"
date: "YYYY-MM-DD"
title: "<Verification title>"
scope: "<PRs / commits / layers verified>"
status: "verified" # verified | partial | failed | blocked
pr: "<PR number(s) verified>"
pr_url: "<GitHub PR URL>"
branch: "<Before SHA -> After SHA>"
commit: "<After SHA>"
summary: "<One-line verdict: X VERIFIED_LIVE, Y PARTIAL_DIFFERENCE, Z UNVERIFIED/REGRESSION>"
---
```
Include:
1. **Claimed vs Live-Verified Scorecard Table:** `Item | Author Claim | Live-Verified Measurement (Before -> After) | Verdict`.
2. **Raw Evidence Excerpts:** Key `EXPLAIN (ANALYZE, BUFFERS)` lines, `pg_stat_activity` counts, HTTP `p50`/`p95` ms, real `docker` ms, and real `vite build` output.
3. **Discrepancies / Overclaims / Follow-Ups** (if any).
4. Run `node docs/agent-reports/rebuild-index.mjs` to update `docs/agent-reports/INDEX.md`.
