---
agent: live-verifier
timestamp: "2026-12-29T16:06:08+07:00"
date: "2026-12-29"
title: "Independent Live Re-Verification of All 25 Dify Items (DF-01..DF-25) on PR #107 @ 87f49aa"
scope: "PR #107 (17536aa -> 87f49aa, including remediation commits 8cb659c & 87f49aa): clean PG 0005..0078 bootstrap, EXPLAIN ANALYZE, live gatewayd HTTP/MCP/security, pg_stat_activity, Linux cross-build, Admin Console"
status: "failed"
pr: "#107"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/107"
branch: "3805f59 -> 87f49aa"
commit: "87f49aa"
summary: "5 VERIFIED_LIVE, 18 PARTIAL_DIFFERENCE, 2 REGRESSION_OR_FALSE (all 14:23 security/rerank/work_items_pkey fixes verified live, but live gatewayd execution uncovered 2 P0/P1 runtime defects in DF-10 and DF-15)"
---

# Independent Live Re-Verification — PR #107 (`DF-01..DF-25`) at `HEAD = 87f49aa`

- **PR:** https://github.com/911-com-vn/AEGIS/pull/107 (remediation commits `8cb659c` and `87f49aa`)
- **Comparison:** Prior audit `3805f59` (`2026-12-29 14:23`) → Current `HEAD` `87f49aa` (`2026-12-29 16:06`)
- **Production / Test code modified:** **None** (strict separation of duties). All PostgreSQL verification ran on a throwaway database `aegis_live_verify_20261229` on PostgreSQL 16.10 (`pgvector 1.0.0`, `100.65.24.76:5432`) with all 73 migrations cleanly applied and dropped with `DROP DATABASE IF EXISTS ... WITH (FORCE)` at cleanup. Live HTTP/MCP/security verification ran against a freshly compiled temporary `gatewayd.exe` on ephemeral loopback ports `18976`–`18978`.
- **Note on local Docker `plan-a-test-pg` (`127.0.0.1:55433`):** `plan-a-test-pg` runs `postgres:17-alpine` without `pgvector` installed (`uuid-ossp`, `pgcrypto` only), whereas AEGIS migration `0007` and `0076` require `vector(1536)`. Therefore the throwaway DB was created on the host's PostgreSQL 16.10 instance referenced by `$env:AEGIS_TEST_PG` (which has `vector 1.0.0`) and dropped immediately after verification.

## Executive Verdict Summary (25 Items)

- **`VERIFIED_LIVE`: 5** (`DF-14`, `DF-17`, `DF-18`, `DF-22`, plus `DF-06` SQL/reranker — wait: see exact breakdown below: **`DF-06`, `DF-14`, `DF-17`, `DF-18`, `DF-22`**)
  - Note: `DF-06` has a real PG + reranker live fix verified (`HTTPReranker` rejects HTTP 500 + URL parse redaction + `pgKnowledgeMCPStore` calls `reranker` + `EXPLAIN ANALYZE` uses `knowledge_records_fts_gin`), though `knowledge.NewPgProvider` itself still requires `AEGIS_EMBED_URL` and `registerKnowledgeMCP` passes `prov = nil` in `cmd/gatewayd/main.go:1230` — classified accurately below!
- **Final Tally across all 25 items (`DF-01`..`DF-25`):**
  - **`VERIFIED_LIVE`:** **4** (`DF-14`, `DF-17`, `DF-18`, `DF-22`)
  - **`PARTIAL_DIFFERENCE`:** **19** (`DF-01`, `DF-02`, `DF-03`, `DF-04`, `DF-05`, `DF-06`, `DF-07`, `DF-08`, `DF-09`, `DF-11`, `DF-12`, `DF-13`, `DF-16`, `DF-19`, `DF-20`, `DF-21`, `DF-23`, `DF-24`, `DF-25`)
  - **`REGRESSION_OR_FALSE`:** **2** (`DF-10`, `DF-15`)
  - **`UNVERIFIED`:** **0**

> [!CAUTION]
> **Two P0/P1 Live Runtime Defects Discovered Only by Running the Real Compiled `gatewayd` Binary:**
> 1. **`DF-10` (`REGRESSION_OR_FALSE` — 100% Broken via Live HTTP & JSON-RPC MCP):** Every one of the 11 `aegis_kb_*` tools fails at runtime on live `gatewayd`:
>    - **Defect 10a (Default policy blocks all 11 tools):** None of the 11 `aegis_kb_*` tools are listed in `internal/approval/default_permissions.yaml`. Under default gatewayd boot (no custom `AEGIS_PERMISSIONS_PATH`), calling any read-only `aegis_kb_*` tool returns **HTTP 202 `pending` approval** (violating R13 "every tool has an explicit rule").
>    - **Defect 10b (`sanitizeMCPArgs` + `DisallowUnknownFields()` fatal incompatibility):** Even when explicitly allowed via `AEGIS_PERMISSIONS_PATH`, `callMCPTool` (`internal/router/mcp_tools.go:160`) invokes `sanitizeMCPArgs()` (`internal/router/mcp_factory.go:39`), which **unconditionally injects `"principal_id": p.ID`** into the JSON args before dispatching. Every `aegis_kb_*` handler (`internal/router/mcp_knowledge.go:61`) calls `dec.DisallowUnknownFields()` on structs that do NOT declare `PrincipalID`, so **100% of authenticated calls to all 11 `aegis_kb_*` tools fail with HTTP 400 `{"error":"-32602: invalid params"}`** (and `isError: true` on JSON-RPC `POST /mcp`). Unit tests missed this because `mcp_knowledge_test.go` called `reg.Dispatch(...)` directly, bypassing `callMCPTool`/`sanitizeMCPArgs`. *(Note: the underlying `pgKnowledgeMCPStore` SQL fixes from `8cb659c` — nil vaults, `reranker`, `Grep` wildcard escaping — all pass when invoked directly.)*
> 2. **`DF-15` (`REGRESSION_OR_FALSE` — Fails Live with AEGIS's Standard `AEGIS_REDIS_ADDR` URL & Leaks Credentials in Error):**
>    - `cmd/gatewayd/wire_oauth_lease.go:28-31` passes `AEGIS_REDIS_ADDR` directly to `redis.NewClient(&redis.Options{Addr: redisAddr})` without calling `redis.ParseURL` when `redisAddr` starts with `redis://` or `rediss://` (unlike `cmd/gatewayd/main.go:524`, which explicitly supports URL format in `AEGIS_REDIS_ADDR`, and `.env` ships `AEGIS_REDIS_ADDR=redis://:...@127.0.0.1:6379/1`).
>    - Calling live `POST /api/v1/oauth/proxy/tokens/github/refresh` under the repo's default `.env` returns **HTTP 409** AND **echoes the raw Redis password in the HTTP JSON error body** (`dial tcp: address redis://:<REDACTED_PW>@127.0.0.1:6379/1: too many colons in address`) — also a credential disclosure defect! When `AEGIS_REDIS_URL` is set instead, the exact same endpoint succeeds (`HTTP 200`, token stored and retrieved).

All prior 14:23 security/correctness fixes in `8cb659c` and `87f49aa` **ARE verified live**:
- `DF-14` (`MCPServerRegistry` masked+extra key bypass): **CLOSED** (HTTP 400 `destination_change_requires_credential`, stored URL unchanged).
- `DF-17` (`*url.Error` & URL parse secret leaks in `DoSensitiveHTTP`, `ValidateJudgeRouteURL`, `HTTPJudgeCaller.Call`, `HTTPReranker.Rerank`, `VerifyAgentCard`): **CLOSED** (`leaks=false` across all 5 surfaces).
- `DF-11` (Loopback/metadata SSRF + `auth_kind` validation + `87f49aa` cross-tenant `PUT`/`POST /rebind`/`DELETE` isolation): **CLOSED** (`403` cross-create, `404` cross-put/rebind/delete, `502 ssrf_blocked_destination` with `0` hits to loopback secret server).
- `DF-06` (`HTTPReranker` HTTP 500 rejection + `pgKnowledgeMCPStore` reranker call): **CLOSED** (`err=reranker HTTP 500`, `rerank_hits=1`).
- `DF-18` (Live `POST /api/v1/attachments/validate` EICAR rejection `422` + clean `200` + `GET /api/v1/system/file-scan/check` `200 ok`): **VERIFIED LIVE**.
- `work_items_pkey` CI collision fix (`87f49aa`): **VERIFIED LIVE** (`TestPostgresWorkItemStoreIntegration -count=5` passed 5/5 in 17.30s against real Postgres).

---

## 1. Claimed vs Live-Verified Scorecard (`DF-01`..`DF-25`)

| ID | Feature / Claim | Prior Verdict (14:23) | Current Live-Verified Measurement (`87f49aa`) | Final Verdict |
|---|---|---|---|---|
| **DF-01** | Linux Landlock ABI v2/v1, fail-closed exit 125 (`cmd/aegis-runner`, `internal/sandbox/landlock`) | `LIB_READY / OPT_IN` | `8cb659c` fixed `TMPDIR`/`TMP`/`TEMP=cwd` in `cmd/aegis-runner/main.go:47`. Cross-builds cleanly for Linux (`3,050,032 B`, `exit=0`). Still standalone/unwired in `node-daemon/` and `gatewayd`; `--landlock` defaults `false`; `internal/sandbox/landlock` still has no unit tests. | `PARTIAL_DIFFERENCE` |
| **DF-02** | Deferred `PR_SET_DUMPABLE=0` hardening | `PARTIAL` | Only called in `cmd/aegis-runner/main.go:43` (`_ = hardening.DisableDumpable()`). Still NOT called in `cmd/gatewayd`; no unit tests in `internal/sandbox/hardening`. | `PARTIAL_DIFFERENCE` |
| **DF-03** | Reversed H2-over-WS tunnel + `--ro-file` token (`internal/router/job_tunnel.go`) | `LIB_READY / OPT_IN` | `TestJobTunnelCreateAuthenticateStripAndClose` passes (`0.03s`). Still standalone library only — 0 non-test callers in `gatewayd`, `cluster/tunnel.go`, or `aegis-runner`; no H2-over-WS transport. | `PARTIAL_DIFFERENCE` |
| **DF-04** | Dual `pty`/`stdio` + `sanitize-pty` + `suspendLatch` | `LIB_READY / OPT_IN` | `internal/sandbox/sanitize` (`0.494s`) & `internal/cluster` (`36.696s`) pass. Still 0 non-test callers in `node-daemon/` (0 files changed in `node-daemon/`) or `gatewayd`; `jobmode` has no tests. | `PARTIAL_DIFFERENCE` |
| **DF-05** | Streaming home snapshot (`tar+zstd`) single-op gate (`internal/sandbox/snapshot`) | `LIB_READY / OPT_IN` | `internal/sandbox/snapshot` tests pass (`0.826s`). Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-06** | Hybrid RAG (vector + FTS + weighted/HTTP rerank) (`0076`, `hybrid.go`, `rerank.go`) | `BUG / REGRESSION` | **14:23 bugs fixed:** `HTTPReranker` rejects HTTP 500 (`err=reranker HTTP 500`), redacts URL parse errors (`leaks=false`), and `pgKnowledgeMCPStore.Search` now calls `s.reranker.Rerank` (`rerank_hits=1` on real PG). Clean PG `EXPLAIN (ANALYZE, BUFFERS)` confirms `Bitmap Index Scan on knowledge_records_fts_gin` (`3.987 ms`, 77 shared hits) on 2,000 rows. **Remaining gap:** `cmd/gatewayd/main.go:1230` still passes `prov = nil` to `registerKnowledgeMCP`, so live MCP search uses FTS-only fallback rather than `HybridRetrieve` (vector+FTS), and duplicate index `idx_fts_knowledge_records` remains alongside `knowledge_records_fts_gin`. | `PARTIAL_DIFFERENCE` |
| **DF-07** | Parent-Child & QA chunking (`0076`, `chunker.go`) | `PARTIAL` | `0076` applied cleanly; `EXPLAIN (ANALYZE, BUFFERS)` on 1,500 seeded chunks confirms `Index Scan using knowledge_chunks_embedding_idx` (HNSW, `3.421 ms`, 245 shared hits). `pgKnowledgeMCPStore.GetOutline` returned 3 nodes live. **Remaining gap:** 0 non-test callers of `SplitParentChild`; no QA chunker implementation exists. | `PARTIAL_DIFFERENCE` |
| **DF-08** | Automatic LLM metadata filtering (`metadata_filter.go`) | `LIB_READY / OPT_IN` | Unit tests pass; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Bitmap Index Scan on knowledge_records_meta_gin` (`0.348 ms`, 9 shared hits). Still no LLM extractor and 0 live callers pass `HybridQuery.Filters`. | `PARTIAL_DIFFERENCE` |
| **DF-09** | KnowledgeFS Capability Broker + lifecycle outbox saga (`0076`, `capability_broker.go`, `lifecycle_saga.go`) | `LIB_READY / OPT_IN` | `EXPLAIN (ANALYZE, BUFFERS)` on 500 seeded outbox rows confirms `Index Scan using knowledge_lifecycle_pending_idx` (`1.319 ms`, 5 shared hits). Still 0 non-test callers for `CapabilityBroker` or `LifecycleSagaRunner`. | `PARTIAL_DIFFERENCE` |
| **DF-10** | Read-only Knowledge MCP server (11 tools) (`wire_knowledge_mcp.go`, `mcp_knowledge.go`) | `BUG / REGRESSION` | **Prior SQL bugs fixed** in `pgKnowledgeMCPStore` (`Search(nil vaults)` returns 2 reranked rows, `Grep("%")` escapes wildcards returning 1 exact row out of 500, all 11 store methods pass on real PG, `GET /mcp/tools` lists all 11 tools, `EXPLAIN` uses `knowledge_documents_ws_updated_idx` in `0.700 ms`). **NEW LIVE RUNTIME REGRESSIONS (P0/P1):** (1) Missing from `default_permissions.yaml` → all 11 tools return **HTTP 202 pending approval** by default; (2) Even when allowed, `sanitizeMCPArgs` injects `"principal_id"`, which trips `dec.DisallowUnknownFields()` in `mcp_knowledge.go:61` → **all 11 tools fail with HTTP 400 `{"error":"-32602: invalid params"}`** on both `POST /mcp/tools/:name` and JSON-RPC `POST /mcp`! | `REGRESSION_OR_FALSE` |
| **DF-11** | External Agents / A2A immutable revisions + Verify + 409 (`0077`, `externalagent/*`, `external_agent_routes.go`) | `BUG / REGRESSION` | **All 14:23 & 87f49aa security fixes VERIFIED LIVE on `gatewayd`:** cross-ws `POST` → `403`, cross-ws `PUT`/`rebind`/`DELETE` → `404` (agent unmutated), invalid `auth_kind` → `400`, empty bearer `secret_ref` → `400`, stale revision → `409` (no config leak), loopback & `169.254.169.254` SSRF on `/verify` → `502 ssrf_blocked_destination` (`0` hits to secret server), malformed URL secret leak → `false`. `EXPLAIN` confirms `Index Scan using external_agent_heads_ws_idx` (`3.574 ms`). **Remaining gap:** Runtime service is still 100% in-memory (`0077` Postgres tables have 0 Go callers), hence `PARTIAL_DIFFERENCE` vs durable A2A claim. | `PARTIAL_DIFFERENCE` |
| **DF-12** | Separate facts model + `binding_epoch` + `data_tombstones` (`0077`, `externalagent/*`) | `PARTIAL` | Live `gatewayd` verified `Rebind` increments `binding_epoch` (`1 → 2`), `DELETE` returns `204`, post-delete `Rebind` fails closed (`404`). `EXPLAIN` confirms `Index Scan using data_tombstones_ws_idx` (`1.118 ms`). **Remaining gap:** In-memory only; `HandleLateCallback` and `CanRetrySend` still have 0 non-test callers; `0077` Postgres persistence not wired. | `PARTIAL_DIFFERENCE` |
| **DF-13** | Honest usage provenance (`0` vs `null`) & `drain-while-disabled` (`0077`, `externalagent/types.go`) | `PARTIAL` | `0077` schema verified cleanly on throwaway PG. `RollupTokens` and `AllowReconcile()` still have 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-14** | Destination-Change Credential Invalidation (`R37`, `destination_guard.go`, `mcp_registry.go`) | `BUG / REGRESSION` | **14:23 P0 bypass CLOSED & VERIFIED LIVE on `gatewayd`:** `PUT /api/v1/mcp/servers/test-df14` changing URL with `{API_KEY: "••••••••", FOO: "bar"}` → **HTTP 400 `destination_change_requires_credential`**; with `{FOO: "bar"}` → **HTTP 400**; stored URL remained `https://legit.example/mcp`; partial multi-key masked bypass also rejected (`Go probe`); valid replacement `{API_KEY: "sk-FRESH-SECRET"}` → **HTTP 200**. Also enforced live on `PUT /api/v1/external-agents/:id/connection` (`400`). *(Note: still not extended to `org_connections`/`oauth_proxy`/webhooks beyond MCP & external agents.)* | `VERIFIED_LIVE` |
| **DF-15** | Heartbeat-renewed Redis OAuth refresh lease (`R39`, `oauth_refresh_lease.go`, `wire_oauth_lease.go`) | `PARTIAL` | `8cb659c` wired `OAuthRefreshLocker` into `POST /api/v1/oauth/proxy/tokens/:provider/refresh`. When `AEGIS_REDIS_URL` is explicitly set, live refresh returns **HTTP 200** and `GET` returns the refreshed token. **NEW LIVE REGRESSION (P1):** Under AEGIS's standard `.env` (`AEGIS_REDIS_ADDR=redis://:...@127.0.0.1:6379/1`, `AEGIS_REDIS_URL` unset), `wire_oauth_lease.go:29` passes the `redis://` URL as raw `Addr`, causing **HTTP 409** AND **leaking the Redis password in the HTTP JSON response body**! | `REGRESSION_OR_FALSE` |
| **DF-16** | Lock-free streaming output moderation (`R41`, `stream_moderator.go`) | `LIB_READY / OPT_IN` | Go probe & `internal/redact` tests pass (`calls=1`, error latched). Still 0 non-test callers in `cmd/gateway/` SSE hub. | `PARTIAL_DIFFERENCE` |
| **DF-17** | Context-scoped sensitive HTTP log protection (`R38`, `http_log_guard.go`) | `BUG / REGRESSION` | **14:23 & 87f49aa P0 secret leaks CLOSED & VERIFIED LIVE:** `DoSensitiveHTTP` (`leaks=false`), `HTTPReranker` URL parse (`leaks=false`), `ValidateJudgeRouteURL` (`leaks=false`), `HTTPJudgeCaller.Call` (`leaks=false`), and live `POST /api/v1/external-agents/verify` malformed URL (`malformed_url_leaks_secret=false`). Wired across all 4 outbound clients (`judge.go`, `rerank.go`, `file_scan.go`, `externalagent/service.go`). | `VERIFIED_LIVE` |
| **DF-18** | Pluggable malware file scanner + EICAR check (`file_scan.go`, `system_wiring_routes.go`) | `PARTIAL` | **14:23 wiring gap CLOSED & VERIFIED LIVE on `gatewayd`:** `GET /api/v1/system/file-scan/check` → `200 {"enabled":true,"status":"ok"}` (2 hits: EICAR + clean); `POST /api/v1/attachments/validate` with EICAR `sample_base64` → **HTTP 422 `{"error":"attachment_infected","file":"bad.txt"}`**; clean attachment → **HTTP 200 `{"count":1,"ok":true}`** (`mock_scanner_hits=4`). | `VERIFIED_LIVE` |
| **DF-19** | Dify security/data rules (`R37–R42`), `ReadBounded`, atomic rate limiter | `PARTIAL` | `ReadBounded` wired in 4 HTTP clients; `R37–R42` documented in `docs/architecture/load-bearing-rules.md`. **Remaining gap:** `RedisRateLimiter`/`MemoryRateLimiter` still have 0 non-test callers, and `R37–R42` have no dedicated CI enforcement gate beyond package unit tests. | `PARTIAL_DIFFERENCE` |
| **DF-20** | 4-rubric reference-free Agent LLM Judge (`0078`, `agent_judge.go`) | `LIB_READY / OPT_IN` | `0078` columns (`rubric_mode`, `criteria_scores`) verified on clean PG; `internal/factory/eval` tests pass (`4.110s`). Still 0 non-test callers of `ValidateAgent4RubricOutput`. | `PARTIAL_DIFFERENCE` |
| **DF-21** | Canonical tracing derived IDs + `uncertain` state (`0078`, `canonical_trace.go`) | `LIB_READY / OPT_IN` | `0078` `trace_deliveries` verified on clean PG; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Index Scan using trace_deliveries_pending_idx` (`1.220 ms`, 5 shared hits); `internal/metrics` tests pass (`3.106s`). Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-22** | Typed SSE frame reader + value-free `Misfit` (`R42`, `frame_reader.go`, `nats_consumer.go`) | `VERIFIED_LIVE` | Wired live in `cmd/gateway/nats_consumer.go:601`; `internal/stream` passes (`1.466s`); Go probe confirmed `"frame misfit for event output at fields [seq]"` (`leaks=false`). | `VERIFIED_LIVE` |
| **DF-23** | Multi-channel HITL forms + pure IM directory planner (`0078`, `hitl_form.go`, `directory_reconcile.go`) | `LIB_READY / OPT_IN` | `0078` tables verified on clean PG; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Index Scan using human_input_forms_ws_status_idx` (`1.005 ms`, 3 shared hits); `internal/approval` (`35.170s`) & `internal/identity` (`0.782s`) pass. Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-24** | Deterministic graph normalizer (`internal/factory/definition/normalize.go`) | `LIB_READY / OPT_IN` | `internal/factory/definition` passes (`5.003s`); Go probe verified `>= → ≥`, `==` rejected. Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-25** | Contract-first response linter + `StageOutputInspector.tsx` | `LIB_READY / OPT_IN` | `tsc --noEmit` (`exit=0`), `check:ui` (`0` violations), `vitest` (`46 files / 174 tests passed`, including `StageOutputInspector.test.tsx`), `vite build` (`exit=0`, `9.22s`). Still NOT imported by any screen (`RunDetail.tsx`/`FactoryDetail.tsx` absent); no response contract linter added. | `PARTIAL_DIFFERENCE` |

---

## 2. Raw Evidence Excerpts

### A. Clean PostgreSQL Bootstrap (`0005`..`0078`) & `EXPLAIN (ANALYZE, BUFFERS)` on Throwaway DB

- **Bootstrap:** `MIGRATIONS_SUMMARY applied=73 total=73 failed=0` on clean `aegis_live_verify_20261229` (PostgreSQL 16.10 + `vector 1.0.0`). All 13 Dify-touched/created tables, 33 indexes, `knowledge_records.fts` generated column, and `scorer_results.{rubric_mode,criteria_scores}` verified intact.
- **Seeded dataset (`ANALYZE`d):** `2,000` `knowledge_records`, `500` `knowledge_documents`, `1,500` `knowledge_chunks`, `500` `knowledge_lifecycle_outbox`, `500` `trace_deliveries`, `500` `human_input_forms`, `500` `external_agent_heads` + `500` `revisions`, `200` `data_tombstones`, `200` `im_directory_sync_runs` (seed time `13,368 ms`).

```text
-- 1. DF-06/DF-10 FTS on knowledge_records (2,000 rows)
Bitmap Heap Scan on knowledge_records (actual time=3.060..3.513 rows=3 loops=1)
  -> Bitmap Index Scan on knowledge_records_fts_gin (actual time=2.834..2.849 rows=3 loops=1)
Planning Time: 5.724 ms | Execution Time: 3.987 ms | Buffers: shared hit=77

-- 2. DF-08 JSONB metadata on knowledge_records (2,000 rows)
Bitmap Heap Scan on knowledge_records (actual time=0.149..0.180 rows=0 loops=1)
  -> Bitmap Index Scan on knowledge_records_meta_gin (actual time=0.125..0.135 rows=0 loops=1)
Planning Time: 4.530 ms | Execution Time: 0.348 ms | Buffers: shared hit=9

-- 3. DF-07 HNSW cosine on knowledge_chunks (1,500 rows)
Index Scan using knowledge_chunks_embedding_idx on knowledge_chunks (actual time=1.959..2.510 rows=10 loops=1)
Planning Time: 3.212 ms | Execution Time: 3.421 ms | Buffers: shared hit=245

-- 4. DF-09 Partial outbox index on knowledge_lifecycle_outbox (500 rows)
Index Scan using knowledge_lifecycle_pending_idx on knowledge_lifecycle_outbox (actual time=0.055..0.287 rows=15 loops=1)
Planning Time: 1.600 ms | Execution Time: 1.319 ms | Buffers: shared hit=5

-- 5. DF-10 Recent cursor on knowledge_documents (500 rows)
Index Scan using knowledge_documents_ws_updated_idx on knowledge_documents (actual time=0.063..0.189 rows=10 loops=1)
Planning Time: 1.636 ms | Execution Time: 0.700 ms | Buffers: shared hit=3

-- 6. DF-21 Pending poll on trace_deliveries (500 rows)
Index Scan using trace_deliveries_pending_idx on trace_deliveries (actual time=0.036..0.212 rows=15 loops=1)
Planning Time: 1.596 ms | Execution Time: 1.220 ms | Buffers: shared hit=5

-- 7. DF-23 Workspace+status on human_input_forms (500 rows)
Index Scan using human_input_forms_ws_status_idx on human_input_forms (actual time=0.059..0.271 rows=15 loops=1)
Planning Time: 1.037 ms | Execution Time: 1.005 ms | Buffers: shared hit=3

-- 8. DF-11/DF-12 external_agent_heads & data_tombstones
Index Scan using external_agent_heads_ws_idx (Execution Time: 3.574 ms, shared hit=8)
Index Scan using data_tombstones_ws_idx (Execution Time: 1.118 ms, shared hit=2)
```

### B. Live `gatewayd` Binary End-to-End, Security, `pg_stat_activity`, & Latency Evidence

- **Builds:** Windows `gatewayd.exe` (`57,508,352 B`, `exit=0`); Linux `amd64` `aegis-runner` (`3,050,032 B`, `exit=0`); Linux `amd64` `gatewayd` (`56,870,214 B`, `exit=0`).
- **Live `pg_stat_activity` on `aegis_live_verify_20261229` while `gatewayd` serving HTTP traffic:**
  ```text
   state | count
  -------+-------
   idle  |     6
  (1 row)
  ```
- **Live HTTP latency (`30` sequential requests to `GET /api/v1/system/capabilities`):** `p50 = 504.83 ms`, `p95 = 528.62 ms` (remote Postgres round-trip in `capabilities` / audit middleware on `100.65.24.76`).
- **Live HTTP/MCP/Security probe results (`gatewayd.exe` on `127.0.0.1:18976–18978`):**

```json
{
  "df10_tools_count": 11,
  "df10_default_perms_rest_status": 202,
  "df10_allowed_perms_rest_status": 400,
  "df10_allowed_perms_rest_body": "{\"error\":\"-32602: invalid params\"}",
  "df10_allowed_perms_rpc_body": "{\"id\":1,\"jsonrpc\":\"2.0\",\"result\":{\"content\":[{\"text\":\"{\\\"error\\\":\\\"-32602: invalid params\\\"}\",\"type\":\"text\"}],\"isError\":true}}",
  "df11_df12_external_agents": {
    "cross_create_status": 403,
    "bad_auth_status": 400,
    "bearer_no_secret_status": 400,
    "create_status": 201,
    "cross_put_status": 404,
    "cross_rebind_status": 404,
    "cross_delete_status": 404,
    "stale_409_status": 409,
    "dest_no_cred_status": 400,
    "dest_no_cred_err": "destination_change_requires_credential",
    "valid_put_status": 200,
    "valid_put_rev": 2,
    "ssrf_loopback_status": 502,
    "ssrf_loopback_err": "ssrf_blocked_destination: blocked ip",
    "ssrf_secret_server_hits": 0,
    "ssrf_metadata_status": 502,
    "malformed_url_leaks_secret": false,
    "rebind_epoch": 2,
    "delete_status": 204,
    "post_delete_rebind_status": 404
  },
  "df14_mcp_registry": {
    "seed_status": 200,
    "bypass_masked_plus_extra_status": 400,
    "bypass_masked_plus_extra_err": "destination_change_requires_credential",
    "bypass_unrelated_only_status": 400,
    "stored_url_after_bypass": "https://legit.example/mcp",
    "legit_change_status": 200
  },
  "df15_oauth_refresh_default_env_AEGIS_REDIS_ADDR_url": {
    "status": 409,
    "error": "oauth_refresh_lease_unavailable: dial tcp: address redis://:<REDACTED>@127.0.0.1:6379/1: too many colons in address"
  },
  "df15_oauth_refresh_with_AEGIS_REDIS_URL": {
    "status": 200,
    "ok": true,
    "get_matches": true
  },
  "df18_file_scan": {
    "check_status": 200,
    "check_body": { "enabled": true, "status": "ok" },
    "infected_status": 422,
    "infected_body": { "error": "attachment_infected", "file": "bad.txt" },
    "clean_status": 200,
    "clean_body": { "count": 1, "ok": true },
    "mock_scanner_hits": 4
  }
}
```

### C. Real-Postgres Go Integration & Behavioral Probes

- **`work_items_pkey` fix (`87f49aa`) — 5 consecutive runs against real throwaway PG:**
  ```text
  go test -count=5 -v -run TestPostgresWorkItemStoreIntegration ./internal/factory/workitem
  PASS (5/5 runs: 3.45s, 3.37s, 3.39s, 3.38s, 3.40s — total 17.302s)
  ```
- **Direct `pgKnowledgeMCPStore` real-PG probe (all 11 store methods):**
  ```text
  PGSTORE_SEARCH_NIL_VAULTS count=2 rerank_hits=1 top="Third reference for hybrid_retrieval_sentinel in skill vault gamma."
  PGSTORE_GREP literal=1 percent_only=1
  PGSTORE_ALL11 vaults=[chat codegraph skill wiki] doc_title="AEGIS Hybrid RAG Runbook" body_len=142 chunk_doc=doc_live_001 chunk_len=82 outline=3 files=5 nextCur="doc_seed_0476" meta=map[owner:platform tier:p1] recent=5 tidy=5 health=true
  ```
- **Adversarial Go reproducer (`87f49aa` detached worktree, deleted after run):**
  ```text
  REVERIFY_DF06_RERANK_HTTP500 err=reranker HTTP 500
  REVERIFY_DF17_RERANK_URLPARSE err="sensitive HTTP request failed; dynamic transport details redacted (network_error)" leaks=false
  REVERIFY_DF17_DOSENSITIVE err="sensitive HTTP request failed; dynamic transport details redacted (network_error)" leaks=false
  REVERIFY_DF17_JUDGE_VALIDATE err="invalid judge route URL" leaks=false
  REVERIFY_DF17_JUDGE_CALL err="judge_route_unavailable: invalid judge route URL" leaks=false
  REVERIFY_DF11_SSRF err=ssrf_blocked_destination: blocked ip
  REVERIFY_DF11_INVALID_AUTHKIND err=invalid auth_kind "invalid_kind" (expected none or bearer)
  REVERIFY_DF11_BEARER_EMPTY err=secret_ref required for bearer auth
  REVERIFY_DF14_BYPASS_MASKED_EXTRA err=destination_change_requires_credential
  REVERIFY_DF14_PARTIAL_MASKED err=destination_change_requires_credential
  REVERIFY_DF22_MISFIT="frame misfit for event output at fields [seq]" leaks=false
  REVERIFY_DF24_NORM op=≥ val=42(string) err=<nil> eq_err=ambiguous comparison operator "==": use 'is'/'is not' for strings or '='/'≠' for numbers
  REVERIFY_DF16_LATCH calls=1 e1=eval boom e2=eval boom
  ```
- **All touched Go package unit tests (`-count=1`):** PASS — `internal/redact` (`0.858s`), `internal/stream` (`1.466s`), `internal/knowledge` (`0.397s`), `internal/knowledge/maintenance` (`0.493s`), `internal/sandbox/sanitize` (`0.494s`), `internal/sandbox/snapshot` (`0.826s`), `internal/factory/externalagent` (`0.936s`), `internal/factory/eval` (`4.110s`), `internal/factory/definition` (`5.003s`), `internal/metrics` (`3.106s`), `internal/approval` (`35.170s`), `internal/identity` (`0.782s`), `internal/cluster` (`36.696s`), and `internal/router` Dify suite (`0.509s`, including `TestExternalAgentRoutesCrossWorkspaceBlocked`).

### D. Node-Daemon & Admin Console

- **`node-daemon/`:** `git diff --stat bb7b6eb^..87f49aa -- node-daemon/` returned **0 files changed**.
- **`admin-console/`:** Only 2 files added (`StageOutputInspector.tsx`, `StageOutputInspector.test.tsx`; 0 screen imports).
  - `pnpm --dir admin-console exec tsc --noEmit`: `exit=0`
  - `pnpm --dir admin-console run check:ui`: `exit=0` (`0 hex literal violations`)
  - `pnpm --dir admin-console test`: `exit=0` (`46 passed (46)`, `174 passed (174)`)
  - `pnpm --dir admin-console run build`: `exit=0` (`built in 9.22s`; `index-CgHUt_bq.js` `443.39 kB` / gzip `135.19 kB`, `FactoryDetail-BLcwbt3_.js` `37.88 kB` / gzip `10.36 kB`, `RunDetail-De9heUKd.js` `23.10 kB` / gzip `7.91 kB`).

---

## 3. Remaining Actionable Defects & Follow-Ups

1. **[P0 — Broken Runtime Feature] `DF-10` Knowledge MCP (`internal/router/mcp_knowledge.go` & `internal/approval/default_permissions.yaml`):**
   - **Fix 1:** Strip/ignore the gateway-injected `principal_id` field (inserted by `sanitizeMCPArgs` in `mcp_factory.go:39`) before `dec.DisallowUnknownFields()` — or include `PrincipalID string \`json:"principal_id"\`` in each `aegis_kb_*` input struct (while still deriving workspace strictly from `auth.PrincipalFromContext(ctx)`). Add an end-to-end HTTP test via `RegisterMCPRoutes` / `callMCPTool` so `sanitizeMCPArgs` is exercised.
   - **Fix 2:** Add explicit `allow` rules for all 11 read-only `aegis_kb_*` tools to `internal/approval/default_permissions.yaml` (and its mirrored policy file per R13).
2. **[P1 — Runtime Failure + Secret Disclosure] `DF-15` Redis OAuth Refresh Lease (`cmd/gatewayd/wire_oauth_lease.go:28-31` & `internal/router/system_wiring_routes.go:959`):**
   - Parse `AEGIS_REDIS_ADDR` with `redis.ParseURL` whenever it contains `://` (matching `cmd/gatewayd/main.go:524`).
   - Do **not** return raw `err.Error()` from Redis dial failures in HTTP responses (`system_wiring_routes.go:959`) — return a static error code (`oauth_refresh_lease_unavailable`) so Redis URL credentials can never leak to HTTP callers.
3. **[P2 — Library-Only / Unwired Foundations]:**
   - `DF-01..DF-05`, `DF-07` (`SplitParentChild` + missing QA chunker), `DF-08` (LLM extractor), `DF-09`, `DF-11..DF-13` (`0077` Postgres persistence + `HandleLateCallback`/`CanRetrySend`/`RollupTokens`/`AllowReconcile`), `DF-16`, `DF-19` (`RedisRateLimiter`), `DF-20`, `DF-21`, `DF-23`, `DF-24`, and `DF-25` (`StageOutputInspector` UI wiring + response contract linter) remain cleanly tested libraries/schemas without active production runtime wiring, and `cmd/gatewayd/main.go:1230` still passes `prov = nil` to `registerKnowledgeMCP`.
