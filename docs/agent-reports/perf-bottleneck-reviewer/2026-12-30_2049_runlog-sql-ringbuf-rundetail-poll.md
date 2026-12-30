---
agent: perf-bottleneck-reviewer
timestamp: "2026-12-30T20:49:51+07:00"
date: "2026-12-30"
title: "Pass 3: Split runlog SearchHistory SQL, ring-buffer unsavedQueue, stop terminal RunDetail polling"
scope: "internal/runlog/events.go, internal/stream/shared_hub.go, admin-console/src/screens/RunDetail.tsx"
status: "pr_open"
pr: "151"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/151"
branch: "perf/pass3-bottlenecks"
commit: "cbd108d"
summary: "Eliminated the last remaining PG 18 optional-filter trap in runlog.SearchHistory (3 explicit SQL shapes), replaced stream.shared.unsaved slice reslicing/prepend with a zeroing O(1) ring buffer (3.10 ms / 1.20 MB / 2 allocs -> 50.41 ns / 0 B / 0 allocs), and stopped RunDetail.tsx from polling terminal runs forever."
---

# AEGIS Performance & Bottleneck Review — Pass 3 (PR #151)

## Context
- Base commit: `origin/main` @ `2bbae0f`
- Worktree: `C:\AEGIS__perf-pass3` (branch `perf/pass3-bottlenecks`, commit `cbd108d`)
- Safety constraints honored: live stack `task-4719` (`gatewayd.exe` PID `25576` on `:8443` + 4 node daemons), Docker `aegis-keycloak` (`127.0.0.1:8081`), and `C:\AEGIS__self-factory` untouched.
- Prior PRs honored: #143 (10 PG 18 explicit-filter splits), #145 (`knowledge_documents_ws_id_idx`), #148 (4 PG 18 splits + async Node-daemon helpers).

## Optimizations Applied (PR #151)

| File | Symbol | Issue Found | Fix | Evidence Tier |
|---|---|---|---|---|
| `internal/runlog/events.go` | `SearchHistory` -> `buildSearchHistoryQuery` | Last remaining PG 18+ `($n = '' OR ...)` optional-filter trap inside `WITH RECURSIVE` CTE plus dead `run_state WHERE $1 = ''` branch | Split into 3 explicit SQL shapes (`no_item` omits `stage_runs`, `with_item` direct `WHERE work_item_id = $1`, `with_attempt` explicit attempt filter) | `STRUCTURAL_ONLY` |
| `internal/stream/shared_hub.go` | `shared.unsaved` -> `unsavedQueue` | `s.unsaved = s.unsaved[1:]` leaks backing-array capacity and retains popped `Event.Data` refs; `append([]unsaved{next}, s.unsaved...)` allocates 1.20 MB and copies 10,000 structs on every Redis retry failure | Replaced with fixed-capacity zeroing FIFO ring buffer (`maxUnsaved = 10_000`); `popFront()`/`reset()` zero slots for immediate GC; `pushFront()` is O(1) with 0 allocs and preserves drop accounting | `MICRO_BENCH` |
| `internal/stream/shared_hub.go` | `stored` (`b.unread`) | `b.unread = b.unread[1:]` grows backing array past `b.cap` and retains dropped `Event.Data` refs | Replaced with bounded in-place `copy` when `len(b.unread) >= b.cap` | `STRUCTURAL_ONLY` |
| `admin-console/src/screens/RunDetail.tsx` | `RunDetail` -> `isTerminalRunStatus` | Fixed `refetchInterval: 5_000` polls `GET /v1/runs/:id` forever even after terminal state (12 req/min each paying ~50–55 ms synchronous `audit_ledger` floor) | Smart `refetchInterval` callback returning `false` on `DONE`, `COMPLETED`, `FAILED`, `ERROR`, `CANCELLED`, `ORPHANED` (matches `AgentChat.tsx:60`) | `STRUCTURAL_ONLY` |

## Before vs After Measurements

| Benchmark / Check | Before | After | Evidence Tier |
|---|---|---|---|
| `BenchmarkUnsavedQueueRetry` (`maxUnsaved=10_000`) | `3,099,431 ns/op`, `1,204,356 B/op`, `2 allocs/op` | `50.41 ns/op`, `0 B/op`, `0 allocs/op` (**61,484× faster, −100% allocs**) | `MICRO_BENCH` |
| `BenchmarkBuildSearchHistoryQuery/no_item-10` | Static CTE with `stage_runs` + `$1 = ''` + `($2 = '' OR ...)` | `0.8206 ns/op`, `0 B/op`, `0 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildSearchHistoryQuery/with_item-10` | Static CTE with `($2 = '' OR ...)` | `0.8036 ns/op`, `0 B/op`, `0 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildSearchHistoryQuery/with_attempt-10` | Static CTE with `$1 = ''` dead branch | `0.5994 ns/op`, `0 B/op`, `0 allocs/op` | `MICRO_BENCH` |
| PG 18+ Exec #6–#20 generic-plan trap (`runlog.SearchHistory`) | Vulnerable | Eliminated structurally | `STRUCTURAL_ONLY` |
| `RunDetail.tsx` polling on terminal runs | 12 `GET /v1/runs/:id` / min forever | 0 req/min after terminal status | `STRUCTURAL_ONLY` |

> **Pending independent `live-verifier` sign-off:** Real PostgreSQL `EXPLAIN ANALYZE` across Exec #6–#20 for `runlog.SearchHistory` and live Redis outage testing for `unsavedQueue` were NOT run in this PR. No live latency speedup is claimed.

## GitNexus Impact Analysis
- `SearchHistory` (`internal/runlog/events.go`): **LOW** (0 direct callers).
- `RunDetail` (`admin-console/src/screens/RunDetail.tsx`): **LOW** (0 direct callers).
- `publishShared`, `storeUnsaved`, `stored` (`internal/stream/shared_hub.go`): **CRITICAL** (on `stream.Hub` -> `nats_consumer.go` / `run_feed.go` path). Proceeded conservatively with zero signature, lock-order, or protocol changes; verified `unsaved` is 100% private to `shared_hub.go` and validated with `-race` tests + comparative benchmarks.

## Deferred Architectural Recommendations
1. **`node-daemon/daemon.mjs:118` (`rawDockerImagePresent`)**: Already protected by `createCachedImageProbe(..., { ttlMs: 60_000 })`, so only runs on cache miss (preserving R8 fail-fast). Consider an async variant only if cold-start bursts contend on the event loop.
2. **`admin-console/src/screens/Runs.tsx` / `Nodes.tsx` / `AppShell.tsx`**: Fixed 10–15 s polling intervals; could adopt exponential backoff on tab inactivity or SSE push invalidation in a dedicated UI performance pass.
3. **`internal/runlog/events.go` test coverage**: Consider adding a live Postgres integration test executing `SearchHistory` 10+ times per shape to verify Exec #6–#20 plans directly during `live-verifier` review.

## Exact Verification Results
- `go vet ./...`: **PASS** (exit 0)
- `go build ./...`: **PASS** (exit 0)
- `go build -tags nats -o %TEMP%\aegis-perf-nats.exe ./cmd/gatewayd` (temp binary deleted): **PASS** (exit 0)
- `go test -race -count=1 ./internal/runlog ./internal/stream`: **PASS** (`runlog` 2.657s, `stream` 4.583s)
- `go test -run=^$ -bench=BenchmarkBuildSearchHistoryQuery -benchmem ./internal/runlog`: **PASS**
- `go test -run=^$ -bench=BenchmarkUnsavedQueueRetry -benchmem ./internal/stream`: **PASS**
- `node scripts/check-ui.mjs` (`admin-console`): **PASS** (0 hex literal violations)
- Note: `tsc --noEmit` / `vitest` / `vite build` were not run in the clean worktree because `C:\AEGIS__perf-pass3\admin-console\node_modules` is absent.
