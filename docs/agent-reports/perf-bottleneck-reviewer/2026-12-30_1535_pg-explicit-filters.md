---
agent: perf-bottleneck-reviewer
timestamp: "2026-12-30T15:35:00+07:00"
date: "2026-12-30"
title: "Split optional-filter SQL to eliminate PG 18 generic-plan traps"
scope: "internal/factory/{artifact,selfimprove,integration,integration/pgsource,worker}, internal/workspace/connections, cmd/gatewayd/wire_{authz,factory_adapters,knowledge_mcp}.go"
status: "pr_open"
pr: "143"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/143"
branch: "perf/pg-explicit-filters"
commit: "d718339"
summary: "Eliminated 10 PG 18+ optional-filter generic-plan trap queries (`($n = '' OR col = $n)`) across 9 hot-path pgx store files following PR #92's explicit SQL pattern; added unit tests + Go micro-benchmarks."
---

# AEGIS Performance & Bottleneck Review — PG 18 Explicit Filter Queries (PR #143)

## Context
- Base commit: `origin/main` @ `e666d78`
- Worktree: `C:\AEGIS__perf-pg-explicit-filters` (live stack `task-4719` and `aegis-keycloak` untouched)
- Already merged prior perf PRs avoided: #84, #88, #89, #90, #91, #92, #138, #139 (and open #142 for CI e2e sharding)

## Optimizations Applied (PR #143)

| File | Function | Issue Found | Fix | Evidence Tier |
|---|---|---|---|---|
| `internal/factory/artifact/postgres_store.go:94` | `List` | 4 optional `($n::text = '' OR col=$n)` predicates + always-planned correlated cursor subquery | Extracted `buildArtifactListQuery` omitting unused predicates and cursor subquery | `STRUCTURAL_ONLY` |
| `internal/factory/selfimprove/store.go:542` | `ListProposals` | 4 optional `($n::text = '' OR col=$n)` predicates + always-planned correlated cursor subquery | Extracted `buildProposalListQuery` omitting `WHERE` when unfiltered and cursor subquery when unpaginated | `STRUCTURAL_ONLY` |
| `internal/factory/integration/deliveries.go:542` | `LastDelivery` | Optional `factory_id`, `source`, and `is_test` predicates | Extracted `buildLastDeliveryQuery` with explicit branches | `STRUCTURAL_ONLY` |
| `internal/factory/integration/pgsource/pg_automation_source.go:75` | `ListForEvent` | `($1 = '' OR a.workspace_id = $1)` | Split into explicit scoped vs global queries (added `pgx/v5` import) | `STRUCTURAL_ONLY` |
| `internal/factory/worker/broker_trace.go:256` | `ListByRun` | `($2::text = '' OR workspace_id = $2)` | Split into explicit workspace-scoped vs run-only queries | `STRUCTURAL_ONLY` |
| `internal/workspace/connections/store.go:181` | `ListOrgConnections` | `($1::text = '' OR tenant_id = $1)` | Split into explicit tenant-scoped vs unfiltered queries | `STRUCTURAL_ONLY` |
| `cmd/gatewayd/wire_authz.go:23` | `ListRules` | `$1 = '' OR workspace_id = $1` (**GitNexus HIGH risk** on `wireAuthz` reload path) | Split into explicit workspace-scoped vs unfiltered queries (signature & semantics unchanged) | `STRUCTURAL_ONLY` |
| `cmd/gatewayd/wire_factory_adapters.go:91,115` | `FindPRLinkScoped`, `FindByGithubPRScoped` | Optional `workspace_id`, `factory_id`, `pr_url`, `repo/number` predicates | Built explicit SQL predicates dynamically with exact positional placeholders | `STRUCTURAL_ONLY` |
| `cmd/gatewayd/wire_knowledge_mcp.go:246` | `ListFiles` | `($2 = '' OR vault = $2) AND ($3 = '' OR id < $3)` | Built explicit SQL predicates omitting unused `vault`/`cursor` clauses | `STRUCTURAL_ONLY` |

## Before vs After Measurements

| Benchmark / Check | Before | After | Evidence Tier |
|---|---|---|---|
| `BenchmarkBuildArtifactListQuery-10` | Inline static string with 4 optional OR predicates | `2523 ns/op`, `928 B/op`, `7 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildProposalListQuery-10` | Inline static string with 4 optional OR predicates | `4709 ns/op`, `1408 B/op`, `11 allocs/op` | `MICRO_BENCH` |
| `BenchmarkBuildLastDeliveryQuery-10` | Inline static string with 3 optional OR predicates | `4649 ns/op`, `1377 B/op`, `7 allocs/op` | `MICRO_BENCH` |
| PG 18+ Exec #6–#20 generic-plan fallback on 10 queries | Vulnerable (`$n = '' OR col = $n`) | Eliminated structurally (explicit SQL per filter shape) | `STRUCTURAL_ONLY` |

> **Pending independent `live-verifier` sign-off:** Real PostgreSQL `EXPLAIN ANALYZE` across Exec #6–#20 was NOT run in this PR. No live latency speedup is claimed (authenticated HTTP `GET`s also carry a ~50–55 ms synchronous `audit_ledger` floor).

## Deferred Architectural Recommendations
1. **`internal/factory/decisions/store.go:83`** (`List`): Contains `($2 = '' OR factory_id = $2) AND ($3 = '' OR work_item_id = $3) AND ($4 = '' OR made_by_kind = $4) AND ($5 = 0 OR COALESCE(about, id) < $5)` combined with `WITH firsts AS (...)` and unnest word-search — good candidate for a follow-up PR with live `EXPLAIN ANALYZE` verification.
2. **`node-daemon/worktree.mjs:79,95`** (`execFileSync('git', ...)`) and **`node-daemon/executors/setup_commands.mjs:25`** (`spawnSync('sh', ...)`): Convert to async spawn helpers to prevent event-loop stalls during git worktree creation/removal or setup commands.
3. **Standalone `sql.Open("pgx", dsn)` call sites** (`internal/approval/postgres_store.go:58`, `internal/audit/postgres.go:30`, `internal/automation/outbox_dispatcher.go:53`, `internal/capability/token_store.go:128`, `internal/cluster/postgres_run_state.go:84`, `internal/identity/principal_store_pg.go:28`, `internal/workspace/registry_pg.go:27`): Confirm none are invoked outside `pgpoolcfg.OpenSharedSQLDB` in production wiring.

## Exact Verification Results
- `go vet ./...`: **PASS** (exit 0)
- `go build ./...`: **PASS** (exit 0)
- `go build -tags nats -o %TEMP%\aegis-perf-nats.exe ./cmd/gatewayd && del ...`: **PASS** (exit 0)
- `go test -race -count=1 ./internal/factory/artifact ./internal/factory/selfimprove ./internal/factory/integration ./internal/factory/integration/pgsource ./internal/factory/worker ./internal/workspace/connections`: **PASS** (6/6 packages)
- `go test -run=^$ -bench=BenchmarkBuild -benchmem ./internal/factory/artifact ./internal/factory/selfimprove ./internal/factory/integration`: **PASS** (3/3 packages)
- `go test -race -count=1 ./cmd/gatewayd`: **1 pre-existing/unrelated failure** — `TestServiceAccountTokensOverHTTP` timed out at `wire_service_accounts_test.go:323: i/o timeout` (also reproduces without `-race` in 2.69s; Fiber `app.App.Test` default 1s timeout in this env). Does not call any modified function.
- `gitnexus_impact` (`repo: "AEGIS"`): Ran on all modified symbols before editing; only `ListRules` (`cmd/gatewayd/wire_authz.go`) reported `HIGH` risk (callers: `wireAuthz`, `RegisterAuthzRuleRoutes`). Signature and behavior unchanged.
