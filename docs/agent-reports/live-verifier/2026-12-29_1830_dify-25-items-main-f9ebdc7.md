---
agent: live-verifier
timestamp: "2026-12-29T18:30:48+07:00"
date: "2026-12-29"
title: "Independent Live Verification of All 25 Dify Items (DF-01..DF-25) on origin/main @ f9ebdc7"
scope: "origin/main @ f9ebdc7 (PR #107 a263b69, PR #109 61f6264, PR #111 7935a77, PR #113 5a23d6f, PR #112 f9ebdc7): clean PG 0005..0080 bootstrap, EXPLAIN ANALYZE, live gatewayd HTTP/MCP/OAuth/security, pg_stat_activity, Linux WSL2 Landlock confinement, cross-builds, Go tests, Admin Console"
status: "partial"
pr: "#107, #111, #112, #113"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/112"
branch: "87f49aa -> f9ebdc7"
commit: "f9ebdc7"
summary: "6 VERIFIED_LIVE, 19 PARTIAL_DIFFERENCE, 0 REGRESSION_OR_FALSE, 0 UNVERIFIED (PR #112 closed both P0/P1 live defects in DF-10 and DF-15; PR #113 Landlock thread confinement live-verified on Linux 6.6.87.2-WSL2; zero regressions remain)"
---

# Independent Live Verification — `origin/main @ f9ebdc7` (`DF-01..DF-25`)

- **Target Commit:** `f9ebdc7fd06789e03cc7eb5f9cca7d37a8ae219a` (`origin/main`, incorporating PR #107 `a263b69`, PR #109 `61f6264`, PR #111 `7935a77`, PR #113 `5a23d6f`, and PR #112 `f9ebdc7`)
- **Comparison:** Prior audit `87f49aa` (`2026-12-29 16:06`) → Current `origin/main @ f9ebdc7` (`2026-12-29 18:30`)
- **Production / Test code modified:** **None** (strict separation of duties). All builds and tests ran inside a temporary detached worktree (`C:\Users\Administrator\AppData\Local\Temp\aegis-verify-f9ebdc7`), all PostgreSQL checks ran against a throwaway database `aegis_live_verify_f9ebdc7_20261229` on PostgreSQL 16.10 (`pgvector 1.0.0`, `100.65.24.76:5432`), and all live HTTP/MCP/OAuth/security probes ran against a freshly compiled temporary `gatewayd-f9ebdc7.exe` on ephemeral loopback ports `18981`–`18983`. Cleanup verified `VERIFY_DB_REMAINING=0`, `WORKTREE_REMAINING=False`, `BINDIR_REMAINING=False`.

## Executive Verdict Summary (25 Items)

- **`VERIFIED_LIVE`: 6** (`DF-10`, `DF-14`, `DF-15`, `DF-17`, `DF-18`, `DF-22`)
- **`PARTIAL_DIFFERENCE`: 19** (`DF-01`, `DF-02`, `DF-03`, `DF-04`, `DF-05`, `DF-06`, `DF-07`, `DF-08`, `DF-09`, `DF-11`, `DF-12`, `DF-13`, `DF-16`, `DF-19`, `DF-20`, `DF-21`, `DF-23`, `DF-24`, `DF-25`)
- **`REGRESSION_OR_FALSE`: 0**
- **`UNVERIFIED`: 0**

> [!NOTE]
> **Zero `REGRESSION_OR_FALSE` defects remain on `origin/main @ f9ebdc7`.** Both live runtime blockers uncovered in the 16:06 pass (`DF-10` P0 and `DF-15` P1) are **independently verified fixed live** on compiled `gatewayd.exe`, and PR #113 (`DF-01` Landlock `runtime.LockOSThread()`) is **live-verified on a real Linux 6.6.87.2 WSL2 kernel**:
> 1. **`DF-10` (`REGRESSION_OR_FALSE` → `VERIFIED_LIVE`):** With `AEGIS_PERMISSIONS_PATH` **UNSET** (default built-in policy), `GET /mcp/tools` lists all 11 `aegis_kb_*` tools; **ALL 11** return **HTTP 200** with real seeded PostgreSQL rows on `POST /mcp/tools/:name` (zero `202 pending`, zero `400 -32602`); JSON-RPC `POST /mcp` `tools/call` for `aegis_kb_list` and `aegis_kb_search` both return **HTTP 200** with `isError: false`; live `aegis_kb_search` called mock `HTTPReranker` (`rerank_hits=2`); `aegis_kb_grep` escaped `%` returning only 1 literal row out of 2,000; unknown fields (`400 -32602`), `workspace_id` spoofing (`404 not_found`), and cross-tenant document/chunk reads (`400`, zero leaks) all fail closed.
> 2. **`DF-15` (`REGRESSION_OR_FALSE` → `VERIFIED_LIVE`):** With `AEGIS_REDIS_URL` **UNSET** and `AEGIS_REDIS_ADDR` set to the repo's `.env` `redis://:...` URL format: (a) against reachable Redis, `POST /api/v1/oauth/proxy/tokens/github/refresh` returns **HTTP 200** (`ok: true`) and `GET` returns the exact refreshed token; (b) against unreachable `redis://:SUPER_SECRET_LIVE_PW@127.0.0.1:1/0`, it returns **HTTP 409** `{"error":"oauth_refresh_lease_unavailable"}` with **ZERO leak** of `SUPER_SECRET_LIVE_PW` or `redis://`.
> 3. **`DF-01` (PR #113 `5a23d6f` Landlock thread confinement — live-verified on Linux 6.6.87.2-WSL2):** Compiled Linux `amd64` `landlock.test` executed live (`PASS TestRestrictKeepsTheCallerConfined 0.49s`, `0` escapes across 2,000 `runtime.Gosched()` attempts with 32 competing goroutines / `GOMAXPROCS=8`), and live `aegis-runner-linux --landlock --home /tmp/ar_home` denied outside file read (`Permission denied`, `rc=1`) while allowing inside write/read (`ok`, `rc=0`). Overall `DF-01` remains `PARTIAL_DIFFERENCE` solely because `aegis-runner` is still standalone/opt-in (not wired into `node-daemon/` or `gatewayd`).

---

## 1. Claimed vs Live-Verified Scorecard (`DF-01`..`DF-25`)

| ID | Feature / Claim | 16:06 Verdict (`87f49aa`) | Current Live-Verified Measurement (`f9ebdc7`) | Final Verdict |
|---|---|---|---|---|
| **DF-01** | Linux Landlock ABI v2/v1, fail-closed exit 125 (`cmd/aegis-runner`, `internal/sandbox/landlock`) | `PARTIAL_DIFFERENCE` | **PR #113 (`5a23d6f`) live-verified:** `runtime.LockOSThread()` + `TestRestrictKeepsTheCallerConfined` cross-built cleanly (`aegis-runner` `3,050,381 B`, `landlock.test` `4,863,331 B`) and **passed live on Linux 6.6.87.2-WSL2** (`PASS 0.49s`, `rc=0`); live `aegis-runner-linux --landlock` blocked outside read (`Permission denied`, `rc=1`) and allowed inside write (`ok`, `rc=0`). Still standalone/unwired in `node-daemon/` and `gatewayd`; `--landlock` defaults `false`. | `PARTIAL_DIFFERENCE` |
| **DF-02** | Deferred `PR_SET_DUMPABLE=0` hardening | `PARTIAL_DIFFERENCE` | `DisableDumpable` still only called in `cmd/aegis-runner/main.go:43`; not wired in `cmd/gatewayd`; `internal/sandbox/hardening` has no test files. | `PARTIAL_DIFFERENCE` |
| **DF-03** | Reversed H2-over-WS tunnel + `--ro-file` token (`internal/router/job_tunnel.go`) | `PARTIAL_DIFFERENCE` | `TestJobTunnelCreateAuthenticateStripAndClose` passes (`0.04s`). Still 0 non-test callers in `gatewayd`, `cluster`, or `aegis-runner`. | `PARTIAL_DIFFERENCE` |
| **DF-04** | Dual `pty`/`stdio` + `sanitize-pty` + `suspendLatch` | `PARTIAL_DIFFERENCE` | `internal/sandbox/sanitize` passes (`0.522s`). Still 0 non-test callers in `node-daemon/` or `gatewayd`; `jobmode` has no test files. | `PARTIAL_DIFFERENCE` |
| **DF-05** | Streaming home snapshot (`tar+zstd`) single-op gate (`internal/sandbox/snapshot`) | `PARTIAL_DIFFERENCE` | `internal/sandbox/snapshot` passes (`0.511s`). Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-06** | Hybrid RAG (vector + FTS + weighted/HTTP rerank) (`0076`, `hybrid.go`, `rerank.go`) | `PARTIAL_DIFFERENCE` | `internal/knowledge` (`0.353s`) & `maintenance` (`0.442s`) pass. Clean PG `EXPLAIN (ANALYZE, BUFFERS)` confirms `Bitmap Index Scan on knowledge_records_fts_gin` (`0.733 ms`, 9 shared hits) on 2,000 rows; live `gatewayd` `aegis_kb_search` invoked mock `HTTPReranker` (`rerank_hits=2`) and reordered results. **Remaining gap:** `cmd/gatewayd/main.go:1231` still passes `prov = nil` to `registerKnowledgeMCP` (FTS-only fallback instead of vector+FTS `HybridRetrieve`), and duplicate index `idx_fts_knowledge_records` (`0051`) remains alongside `knowledge_records_fts_gin` (`0076`). | `PARTIAL_DIFFERENCE` |
| **DF-07** | Parent-Child & QA chunking (`0076`, `chunker.go`) | `PARTIAL_DIFFERENCE` | `0076` clean; `EXPLAIN (ANALYZE, BUFFERS)` on 1,500 chunks confirms `Index Scan using knowledge_chunks_embedding_idx` (HNSW, `25.073 ms`, 197 shared hits); live `aegis_kb_get_outline` returned 3 nodes (`Overview`, `Architecture`, `Hybrid Search`). Still 0 non-test callers of `SplitParentChild` and no QA chunker. | `PARTIAL_DIFFERENCE` |
| **DF-08** | Automatic LLM metadata filtering (`metadata_filter.go`) | `PARTIAL_DIFFERENCE` | Unit tests pass; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Bitmap Index Scan on knowledge_records_meta_gin` (`1.319 ms`, 11 shared hits). Still no LLM extractor and 0 live callers pass `HybridQuery.Filters`. | `PARTIAL_DIFFERENCE` |
| **DF-09** | KnowledgeFS Capability Broker + lifecycle outbox saga (`0076`, `capability_broker.go`, `lifecycle_saga.go`) | `PARTIAL_DIFFERENCE` | `EXPLAIN (ANALYZE, BUFFERS)` on 500 outbox rows confirms `Bitmap Index Scan on knowledge_lifecycle_pending_idx` (`1.523 ms`, 5 shared hits). Still 0 non-test callers for `CapabilityBroker` or `LifecycleSagaRunner`. | `PARTIAL_DIFFERENCE` |
| **DF-10** | Read-only Knowledge MCP server (11 tools) (`wire_knowledge_mcp.go`, `mcp_knowledge.go`, `default_permissions.yaml`) | `REGRESSION_OR_FALSE` | **PR #112 (`f9ebdc7`) P0 fix VERIFIED LIVE on `gatewayd.exe` with default permissions (`AEGIS_PERMISSIONS_PATH` UNSET):** `GET /mcp/tools` lists all 11 `aegis_kb_*` tools; **11/11** `POST /mcp/tools/:name` calls return **HTTP 200** with real seeded PG results (`list`, `search` + live reranker, `grep("%")` 1/2000 literal match, `read_document`, `read_chunk`, `get_outline` 3 nodes, `list_files` 5 + cursor, `get_metadata`, `recent` 5, `tidy_findings` 5 stale, `health` `OK=true`); JSON-RPC `POST /mcp` `aegis_kb_list` & `aegis_kb_search` return **HTTP 200**, `isError=false`; unknown field → `400 -32602`, `workspace_id` spoof → `404 not_found`, cross-tenant `doc_other_001`/`chunk_other_001` → `400` (`leaks=false`); `EXPLAIN` uses `knowledge_documents_ws_updated_idx` (`0.817 ms`, 3 shared hits). | **`VERIFIED_LIVE`** |
| **DF-11** | External Agents / A2A immutable revisions + Verify + 409 (`0077`, `externalagent/*`, `external_agent_routes.go`) | `PARTIAL_DIFFERENCE` | **Zero regressions — all live security probes pass on `gatewayd.exe`:** cross-ws `POST` → `403`, cross-ws `PUT`/`rebind`/`DELETE` → `404`, bad `auth_kind` → `400`, empty bearer `secret_ref` → `400`, stale rev → `409` (`leaks_secret=false`), destination change without credential → `400 destination_change_requires_credential`, valid `PUT` → `200` (`rev=2`), loopback & `169.254.169.254` SSRF on `/verify` → `502 ssrf_blocked_destination` (`ssrf_secret_hits=0`), malformed URL secret leak → `false`. `EXPLAIN` uses `external_agent_heads_ws_idx` (`1.209 ms`, 3 shared hits). Remains `PARTIAL_DIFFERENCE` because runtime service is in-memory only (`0077` PG tables have 0 Go callers). | `PARTIAL_DIFFERENCE` |
| **DF-12** | Separate facts model + `binding_epoch` + `data_tombstones` (`0077`, `externalagent/*`) | `PARTIAL_DIFFERENCE` | Live `gatewayd.exe`: `Rebind` increments `binding_epoch` (`1 → 2`), `DELETE` → `204`, post-delete `Rebind` → `404`; `EXPLAIN` uses `data_tombstones_ws_idx` (`1.085 ms`, 2 shared hits). Still in-memory only; `HandleLateCallback` and `CanRetrySend` have 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-13** | Honest usage provenance (`0` vs `null`) & `drain-while-disabled` (`0077`, `externalagent/types.go`) | `PARTIAL_DIFFERENCE` | `0077` schema verified cleanly on throwaway PG; `RollupTokens` and `AllowReconcile()` still have 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-14** | Destination-Change Credential Invalidation (`R37`, `destination_guard.go`, `mcp_registry.go`) | `VERIFIED_LIVE` | **Zero regressions — verified live on `gatewayd.exe`:** `PUT /api/v1/mcp/servers/test-df14-clean-f9ebdc7` seed `200`, masked+extra key (`{API_KEY:"••••••••",FOO:"bar"}`) → `400 destination_change_requires_credential`, unrelated-only (`{FOO:"bar"}`) → `400 destination_change_requires_credential`, stored URL unchanged (`https://legit.example/mcp`), fresh replacement (`{API_KEY:"sk-FRESH-2"}`) → `200`. Also verified live on `PUT /api/v1/external-agents/:id/connection` (`400`). | **`VERIFIED_LIVE`** |
| **DF-15** | Heartbeat-renewed Redis OAuth refresh lease (`R39`, `oauth_refresh_lease.go`, `wire_oauth_lease.go`) | `REGRESSION_OR_FALSE` | **PR #112 (`f9ebdc7`) P1 fix VERIFIED LIVE on `gatewayd.exe` (`AEGIS_REDIS_URL` UNSET, `AEGIS_REDIS_ADDR=redis://:...`):** (1) against reachable Redis: `POST /api/v1/oauth/proxy/tokens/github/refresh` → **HTTP 200** (`ok=true`), `GET` → **HTTP 200** (`get_matches=true`); (2) against unreachable `redis://:SUPER_SECRET_LIVE_PW@127.0.0.1:1/0`: **HTTP 409** `{"error":"oauth_refresh_lease_unavailable"}` with **`leaks_secret=false`, `leaks_redis_scheme=false`**. Unit tests in `cmd/gatewayd` & `internal/router` pass. | **`VERIFIED_LIVE`** |
| **DF-16** | Lock-free streaming output moderation (`R41`, `stream_moderator.go`) | `PARTIAL_DIFFERENCE` | `internal/redact` passes (`0.806s`). Still 0 non-test callers of `StreamModerator` in `cmd/gateway/` SSE hub. | `PARTIAL_DIFFERENCE` |
| **DF-17** | Context-scoped sensitive HTTP log protection (`R38`, `http_log_guard.go`) | `VERIFIED_LIVE` | **Zero regressions:** `internal/redact` passes (`0.806s`); live `POST /api/v1/external-agents/verify` with malformed URL containing `DF17_SUPER_SECRET_TOKEN` returned `502` with `malformed_url_leaks_secret=false`; wired across all 4 outbound HTTP clients (`judge.go`, `rerank.go`, `file_scan.go`, `externalagent/service.go`). | **`VERIFIED_LIVE`** |
| **DF-18** | Pluggable malware file scanner + EICAR check (`file_scan.go`, `system_wiring_routes.go`) | `VERIFIED_LIVE` | **Zero regressions — verified live on `gatewayd.exe`:** `GET /api/v1/system/file-scan/check` → `200 {"enabled":true,"status":"ok"}`, `POST /api/v1/attachments/validate` with EICAR → `422 {"error":"attachment_infected","file":"bad.txt"}`, clean attachment → `200 {"count":1,"ok":true}`, `mock_scanner_hits=4`. | **`VERIFIED_LIVE`** |
| **DF-19** | Dify security/data rules (`R37–R42`), `ReadBounded`, atomic rate limiter | `PARTIAL_DIFFERENCE` | `ReadBounded` wired in 4 HTTP clients; `R37–R42` documented. Still 0 non-test callers for `RedisRateLimiter`/`MemoryRateLimiter`, and no dedicated CI enforcement gate for `R37–R42`. | `PARTIAL_DIFFERENCE` |
| **DF-20** | 4-rubric reference-free Agent LLM Judge (`0078`, `agent_judge.go`) | `PARTIAL_DIFFERENCE` | `0078` `scorer_results.{rubric_mode,criteria_scores}` verified on clean PG; `internal/factory/eval` passes (`4.087s`). Still 0 non-test callers of `ValidateAgent4RubricOutput`. | `PARTIAL_DIFFERENCE` |
| **DF-21** | Canonical tracing derived IDs + `uncertain` state (`0078`, `canonical_trace.go`) | `PARTIAL_DIFFERENCE` | `0078` `trace_deliveries` verified on clean PG; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Index Scan using trace_deliveries_pending_idx` (`1.169 ms`, 2 shared hits); `internal/metrics` passes (`1.917s`). Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-22** | Typed SSE frame reader + value-free `Misfit` (`R42`, `frame_reader.go`, `nats_consumer.go`) | `VERIFIED_LIVE` | **Zero regressions:** wired in `cmd/gateway/nats_consumer.go`; `internal/stream` passes (`1.791s`). | **`VERIFIED_LIVE`** |
| **DF-23** | Multi-channel HITL forms + pure IM directory planner (`0078`, `hitl_form.go`, `directory_reconcile.go`) | `PARTIAL_DIFFERENCE` | `0078` tables verified on clean PG; `EXPLAIN (ANALYZE, BUFFERS)` confirms `Index Scan using human_input_forms_ws_status_idx` (`0.812 ms`, 2 shared hits); `internal/approval` (`34.429s`) & `internal/identity` (`0.849s`) pass. Still 0 non-test callers. | `PARTIAL_DIFFERENCE` |
| **DF-24** | Deterministic graph normalizer (`internal/factory/definition/normalize.go`) | `PARTIAL_DIFFERENCE` | `internal/factory/definition` passes (`6.605s`). Still 0 non-test callers of `Normalize`. | `PARTIAL_DIFFERENCE` |
| **DF-25** | Contract-first response linter + `StageOutputInspector.tsx` | `PARTIAL_DIFFERENCE` | Admin Console on `f9ebdc7`: `tsc --noEmit` (`exit=0`), `check:ui` (`0` violations), `vitest` (`46/46` files, `174/174` tests passed), `vite build` (`exit=0`, `9.15s`). Still 0 screen imports of `StageOutputInspector.tsx` and no response contract linter added. | `PARTIAL_DIFFERENCE` |

---

## 2. Raw Evidence Excerpts

### A. Clean PostgreSQL Bootstrap (`0005`..`0080`) & `EXPLAIN (ANALYZE, BUFFERS)` on Throwaway DB

- **Bootstrap:** `MIGRATIONS_SUMMARY applied=74 total=74 failed=0 elapsed_ms=96284 first=0005_audit_ledger.sql last=0080_authz_rules.sql` on PostgreSQL 16.10 (`pgcrypto 1.3`, `uuid-ossp 1.1`, `vector 1.0.0`). All 14 target tables (`0076`–`0078` + `0080_authz_rules.sql`), 7 Dify columns (`knowledge_records.{doc_id,doc_hash,title,metadata,fts[ALWAYS]}` & `scorer_results.{rubric_mode,criteria_scores}`), and 33 Dify indexes verified intact.
- **Seeded dataset (`ANALYZE`d, `12,395 ms`):** `2,000` `knowledge_records`, `500` `knowledge_documents`, `1,500` `knowledge_chunks`, `500` `knowledge_lifecycle_outbox`, `500` `trace_deliveries`, `500` `human_input_forms`, `500` `external_agent_heads` + `500` `external_agent_revisions`, `200` `data_tombstones`, `200` `im_directory_sync_runs`.

```text
-- 1. DF-06/DF-10 FTS on knowledge_records (2,000 rows)
Bitmap Heap Scan on knowledge_records (actual time=0.198..0.284 rows=3 loops=1)
  -> Bitmap Index Scan on knowledge_records_fts_gin (actual time=0.063..0.073 rows=4 loops=1)
Planning Time: 2.122 ms | Execution Time: 0.733 ms | Buffers: shared hit=9

-- 2. DF-08 JSONB metadata on knowledge_records (2,000 rows)
Bitmap Heap Scan on knowledge_records (actual time=0.133..0.414 rows=20 loops=1)
  -> Bitmap Index Scan on knowledge_records_meta_gin (actual time=0.102..0.115 rows=20 loops=1)
Planning Time: 1.770 ms | Execution Time: 1.319 ms | Buffers: shared hit=11

-- 3. DF-07 HNSW cosine on knowledge_chunks (1,500 rows)
Index Scan using knowledge_chunks_embedding_idx on knowledge_chunks (actual time=3.600..24.276 rows=10 loops=1)
Planning Time: 0.706 ms | Execution Time: 25.073 ms | Buffers: shared hit=197

-- 4. DF-09 Partial outbox index on knowledge_lifecycle_outbox (500 rows)
Bitmap Heap Scan on knowledge_lifecycle_outbox (actual time=0.127..0.400 rows=15 loops=1)
  -> Bitmap Index Scan on knowledge_lifecycle_pending_idx (actual time=0.030..0.041 rows=15 loops=1)
Planning Time: 0.567 ms | Execution Time: 1.523 ms | Buffers: shared hit=5

-- 5. DF-10 Recent cursor on knowledge_documents (500 rows)
Index Scan using knowledge_documents_ws_updated_idx on knowledge_documents (actual time=0.037..0.190 rows=10 loops=1)
Planning Time: 0.514 ms | Execution Time: 0.817 ms | Buffers: shared hit=3

-- 6. DF-21 Pending poll on trace_deliveries (500 rows)
Index Scan using trace_deliveries_pending_idx on trace_deliveries (actual time=0.021..0.197 rows=15 loops=1)
Planning Time: 0.508 ms | Execution Time: 1.169 ms | Buffers: shared hit=2

-- 7. DF-23 Workspace+status on human_input_forms (500 rows)
Index Scan using human_input_forms_ws_status_idx on human_input_forms (actual time=0.028..0.218 rows=15 loops=1)
Planning Time: 0.418 ms | Execution Time: 0.812 ms | Buffers: shared hit=2

-- 8. DF-11 external_agent_heads workspace lookup (500 rows)
Index Scan using external_agent_heads_ws_idx on external_agent_heads (actual time=0.038..0.278 rows=20 loops=1)
Planning Time: 0.448 ms | Execution Time: 1.209 ms | Buffers: shared hit=3

-- 9. DF-12 data_tombstones workspace lookup (200 rows)
Index Scan using data_tombstones_ws_idx on data_tombstones (actual time=0.034..0.336 rows=20 loops=1)
Planning Time: 0.433 ms | Execution Time: 1.085 ms | Buffers: shared hit=2
```

### B. Live Compiled `gatewayd.exe` Evidence (`f9ebdc7`, `AEGIS_PERMISSIONS_PATH` UNSET, `AEGIS_DEV_AUTH=1`)

- **Builds (`f9ebdc7` detached worktree):**
  - Windows `amd64` `gatewayd-f9ebdc7.exe`: `53,932,032 B` (`exit=0`)
  - Linux `amd64` `aegis-runner-linux`: `3,050,381 B` (`exit=0`)
  - Linux `amd64` `gatewayd-linux`: `53,309,493 B` (`exit=0`)
  - Linux `amd64` `landlock.test`: `4,863,331 B` (`exit=0`)
- **Live `pg_stat_activity` on `aegis_live_verify_f9ebdc7_20261229` while `gatewayd.exe` serving HTTP traffic:** `idle=7` (shared pool `max_conns=25`).
- **Live HTTP latency (`30` sequential requests to `GET /api/v1/system/capabilities`):** `p50 = 503.16 ms`, `p95 = 594.88 ms` (`30/30` HTTP `200`, remote PG round-trip on `100.65.24.76`).
- **Live HTTP/MCP/OAuth/Security probe results (`127.0.0.1:18981`–`18983`):**

```json
{
  "df10_default_perms_unset": {
    "tools_count": 11,
    "rest_all_11_statuses": {
      "aegis_kb_list": 200,
      "aegis_kb_search": 200,
      "aegis_kb_grep": 200,
      "aegis_kb_read_document": 200,
      "aegis_kb_read_chunk": 200,
      "aegis_kb_get_outline": 200,
      "aegis_kb_list_files": 200,
      "aegis_kb_get_metadata": 200,
      "aegis_kb_recent": 200,
      "aegis_kb_tidy_findings": 200,
      "aegis_kb_health": 200
    },
    "seeded_pg_highlights": {
      "vaults": ["chat", "codegraph", "skill", "wiki"],
      "search_items": 3,
      "search_leaks_other_ws": false,
      "rerank_hits": 2,
      "search_top_reranked": "Third reference for hybrid_retrieval_sentinel in skill vault gamma.",
      "grep_percent_exact_matches": 1,
      "read_document_title": "AEGIS Hybrid RAG Runbook",
      "read_chunk_doc_id": "doc_live_001",
      "outline_nodes": 3,
      "list_files_count": 5,
      "list_files_next_cursor": "doc_seed_0434",
      "metadata": { "owner": "platform", "tier": "p1" },
      "recent_count": 5,
      "tidy_stale_findings": 5,
      "health_ok": true
    },
    "rpc_list": { "status": 200, "isError": false },
    "rpc_search": { "status": 200, "isError": false },
    "adv_unknown_field": { "status": 400, "body": "{\"error\":\"-32602: invalid params\"}" },
    "adv_spoof_ws": { "status": 404, "body": "{\"error\":\"not_found\"}" },
    "adv_cross_doc": { "status": 400, "leaks": false },
    "adv_cross_chunk": { "status": 400, "leaks": false }
  },
  "df15_oauth_redis_url_in_AEGIS_REDIS_ADDR": {
    "reachable_redis": { "refresh_status": 200, "refresh_ok": true, "get_status": 200, "get_matches": true },
    "unreachable_redis_secret_check": {
      "status": 409,
      "body": "{\"error\":\"oauth_refresh_lease_unavailable\"}",
      "leaks_secret": false,
      "leaks_redis_scheme": false
    }
  },
  "df11_df12_df17_external_agents": {
    "cross_create": 403,
    "bad_auth": 400,
    "bearer_empty": 400,
    "create": 201,
    "cross_put": 404,
    "cross_rebind": 404,
    "cross_delete": 404,
    "stale_409": 409,
    "stale_409_leaks_secret": false,
    "dest_no_cred": { "status": 400, "err": "destination_change_requires_credential" },
    "valid_put": { "status": 200, "rev": 2 },
    "ssrf_loopback": { "status": 502, "err": "ssrf_blocked_destination: blocked ip", "secret_hits": 0 },
    "ssrf_metadata": 502,
    "malformed_url": { "status": 502, "leaks_secret": false },
    "rebind_epoch": 2,
    "delete": 204,
    "post_delete_rebind": 404
  },
  "df14_mcp_registry": {
    "seed": 200,
    "bypass_masked_plus_extra": { "status": 400, "err": "destination_change_requires_credential" },
    "bypass_unrelated_only": { "status": 400, "err": "destination_change_requires_credential" },
    "stored_url_after_bypass": "https://legit.example/mcp",
    "legit_change": 200
  },
  "df18_file_scan": {
    "check": { "status": 200, "body": { "enabled": true, "status": "ok" } },
    "infected_eicar": { "status": 422, "body": { "error": "attachment_infected", "file": "bad.txt" } },
    "clean": { "status": 200, "body": { "count": 1, "ok": true } },
    "mock_scanner_hits": 4
  }
}
```

### C. Live Linux Landlock Confinement (`DF-01`, PR #113) & Go Test Suite

- **Live Linux WSL2 execution (`6.6.87.2-microsoft-standard-WSL2 x86_64`):**
  ```text
  === RUN   TestRestrictKeepsTheCallerConfined
  --- PASS: TestRestrictKeepsTheCallerConfined (0.49s)
  PASS
  LL_RC=0
  cat: /tmp/ar_out/s.txt: Permission denied
  AR_OUTSIDE_RC=1
  ok
  AR_INSIDE_RC=0
  ```
- **Targeted Go test suites (`go test -count=1` on `f9ebdc7`):** ALL PASS (`exit=0`):
  - `internal/approval` (`34.429s`), `internal/knowledge` (`0.353s`), `internal/knowledge/maintenance` (`0.442s`), `internal/redact` (`0.806s`), `internal/sandbox/sanitize` (`0.522s`), `internal/sandbox/snapshot` (`0.511s`), `internal/factory/externalagent` (`0.772s`), `internal/factory/eval` (`4.087s`), `internal/factory/definition` (`6.605s`), `internal/metrics` (`1.917s`), `internal/identity` (`0.849s`), `internal/stream` (`1.791s`)
  - `cmd/gatewayd` (`TestParseOAuthRedisOptions`, `TestInitD1SecurityWiringParsesRedisURLInAEGISRedisAddr`): PASS (`0.501s`)
  - `internal/router` (`TestMCPKnowledge11ToolsSecurityAndCaps`, `TestMCPKnowledgeLiveHTTPAndJSONRPCWithDefaultPolicy`, `TestOAuthRefreshWithLease`, `TestOAuthRefreshErrorNeverLeaksRedisCredentials`, `TestExternalAgentRoutesCrossWorkspaceBlocked`, `TestJobTunnelCreateAuthenticateStripAndClose`, `TestMCPServerRegistryMaskingAndEngineRender`): PASS (`0.426s` + `0.563s`)

### D. Admin Console Verification (`f9ebdc7`)

- `git diff --stat 87f49aa..f9ebdc7 -- admin-console/`: 3 files changed (AG-22 AuthzRulesPanel on `Principals.tsx`; zero changes to Dify `StageOutputInspector.tsx`).
- `pnpm exec tsc --noEmit`: `exit=0`
- `pnpm run check:ui`: `exit=0` (`0 hex literal violations in TSX/TS`)
- `pnpm test`: `exit=0` (`46 passed (46)`, `174 passed (174)`)
- `pnpm run build`: `exit=0` (`built in 9.15s`; `index-DtkWw-xW.js` `443.39 kB` / gzip `135.19 kB`, `FactoryDetail-DzODRnjS.js` `37.88 kB` / gzip `10.36 kB`, `RunDetail-DVNcBEq3.js` `23.10 kB` / gzip `7.91 kB`).

---

## 3. Remaining Non-Blocking Follow-Ups (Library-Only / Unwired Foundations)

- **No P0/P1 runtime or security regressions remain on `origin/main @ f9ebdc7`.**
- The 19 `PARTIAL_DIFFERENCE` items represent cleanly built/tested schemas and libraries awaiting future production wiring:
  - `DF-01`–`DF-05`: `aegis-runner` (Landlock + `PR_SET_DUMPABLE=0`), `JobTunnelManager`, `sanitize-pty`/`jobmode`, and `snapshot` remain standalone/opt-in (not wired into `node-daemon/` or `gatewayd`).
  - `DF-06`–`DF-09`: `cmd/gatewayd/main.go:1231` still passes `prov = nil` to `registerKnowledgeMCP` (FTS-only fallback when embedder is absent); duplicate index `idx_fts_knowledge_records` (`0051`) coexists with `knowledge_records_fts_gin` (`0076`); `SplitParentChild` (plus missing QA chunker), LLM metadata extractor, `CapabilityBroker`, and `LifecycleSagaRunner` have 0 non-test callers.
  - `DF-11`–`DF-13`: External Agents routes & security invariants are live, but backed by in-memory state (`0077` PG tables + `HandleLateCallback`/`CanRetrySend`/`RollupTokens`/`AllowReconcile` have 0 non-test callers).
  - `DF-16`, `DF-19`, `DF-20`, `DF-21`, `DF-23`, `DF-24`, `DF-25`: `StreamModerator`, `RedisRateLimiter`, `ValidateAgent4RubricOutput`, `trace_deliveries` worker, HITL forms/IM directory planner, graph `Normalize`, and `StageOutputInspector.tsx` (plus contract response linter) remain unwired into production runtime screens/loops.
