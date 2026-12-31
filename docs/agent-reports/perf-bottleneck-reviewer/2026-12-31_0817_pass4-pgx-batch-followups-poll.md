---
agent: perf-bottleneck-reviewer
timestamp: "2026-12-31T08:17:00+07:00"
date: "2026-12-31"
title: "Pass 4: pgx.Batch N+1 write loops & terminal-run FollowUps polling"
scope: "internal/router, internal/factory/eval, internal/factory/selfimprove, internal/memory, admin-console"
status: "pr_open"
pr: "169"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/169"
branch: "perf/pass4-hotpaths"
commit: "c1feda8"
summary: "Batched 5 PG N+1 write loops with pgx.Batch (N/2P RTTs -> 1 pipelined tx.SendBatch RTT) and stopped FollowUpsPanel 10s polling on terminal runs."
---

# Pass 4 — AEGIS Performance, Bottleneck & Improvement Review

- **Base:** `origin/main` (`991726b`)
- **Worktree:** `C:\AEGIS__perf-pass4` (branch `perf/pass4-hotpaths`)
- **PR:** [#169](https://github.com/911-com-vn/AEGIS/pull/169)
- **Live Sign-off:** **Pending independent `live-verifier` sign-off**

## Optimizations Implemented (Before vs After)

| Optimization | File | Before | After | Evidence Tier |
|---|---|---|---|---|
| Knowledge document chunk ingest | `internal/router/knowledge_routes.go` | `N` sequential `tx.Exec` RTTs inside tx (holding shared pool conn) | `1` pipelined `tx.SendBatch` RTT (`N` queued statements in FIFO order preserving `parent_chunk_id` FK) | `STRUCTURAL_ONLY` |
| Benchmark suite task upsert | `internal/factory/eval/store_pg.go` (`UpsertBenchmarkSuite`) | `T` sequential `tx.Exec` RTTs inside tx | `1` pipelined `tx.SendBatch` RTT | `STRUCTURAL_ONLY` |
| Benchmark run trial creation | `internal/factory/eval/store_pg.go` (`CreateBenchmarkRun`) | `R` sequential `tx.Exec` RTTs inside tx | `1` pipelined `tx.SendBatch` RTT | `STRUCTURAL_ONLY` |
| Self-improve proposal failure claim | `internal/factory/selfimprove/store.go` (`CreateProposal`) | `F` sequential `tx.Exec` RTTs inside tx | `1` pipelined `tx.SendBatch` RTT | `STRUCTURAL_ONLY` |
| Memory curation duplicate merge | `internal/memory/curate.go` (`Curate`) | `2*P` sequential `tx.Exec` RTTs inside tx | `1` pipelined `tx.SendBatch` RTT (strict FIFO per pair) | `STRUCTURAL_ONLY` |
| Follow-ups polling on terminal runs | `admin-console/src/components/FollowUpsPanel.tsx`, `admin-console/src/screens/RunDetail.tsx` | Polls `GET /api/v1/runs/:id/followups` every `10s` indefinitely even on terminal runs | Stops polling (`refetchInterval: false`) when `isTerminal={isTerminalRunStatus(data?.status)}` | `MICRO_BENCH` (`followups_panel.test.ts`: 2/2 passed) |

## Verification Results

- `go vet ./...` ✅ (exit 0)
- `go build ./...` ✅ (exit 0)
- `go build -tags nats -o %TEMP%\aegis-perf-nats.exe ./cmd/gatewayd` ✅ (exit 0, temp binary cleaned up)
- `go test -race -count=1 ./internal/factory/eval ./internal/factory/selfimprove ./internal/memory` ✅ (`eval` 7.874s, `selfimprove` 2.963s, `memory` 8.480s)
- `go test -race -count=1 -v -run [Kk]nowledge ./internal/router` ✅ (2 PASS, 1 SKIP: `TestKnowledgeDocumentsReingestIntegration` skipped because `AEGIS_TEST_PG_DSN` unset)
  - Note: full `./internal/router` `-race` timed out at 10m in unrelated `TestLongToolResultsCanBeReadBack` (`internal/runlog/results.go:78`).
- `pnpm --dir admin-console exec tsc --noEmit` ✅ (exit 0)
- `pnpm --dir admin-console run check:ui` ✅ (`0 hex literal violations in TSX/TS`)
- `pnpm --dir admin-console test -- followups_panel` ✅ (`2 passed`, 9ms)
- `pnpm --dir admin-console run build:embed` ✅ (`vite build` 12.01s, `index-Ck_Evk_o.js` 458.26 kB / gzip 138.99 kB)

## Notes & Deferred Findings

- **Live DB scan:** Zero remaining `($n = '' OR ...)` PG 18+ generic-plan traps found on `origin/main` (Passes 1–3 cleaned them up).
- **Goroutine/ticker scan:** Zero Go `time.NewTicker(` sites found missing `.Stop()` in the surrounding loop.
- **Deferred:** `internal/router/factory_quality_routes.go:610` (`factory_model_race_runs` insert loop) and `internal/factory/lessons/curate.go:124,146` (`retire_proposed` update loop) are small low-frequency N+1 write loops suitable for a follow-up batch pass if telemetry shows contention.
- **Pre-existing test hang:** `TestLongToolResultsCanBeReadBack` in `internal/router` hung for >9m inside `internal/runlog/results.go:78` under `-race` without `AEGIS_TEST_PG_DSN` isolation.
- **Safety:** Live stack `task-4916` (`gatewayd.exe` PID `25620` on `:8443` + 4 node daemons), `aegis-keycloak`, and `C:\AEGIS__self-factory` were untouched.
