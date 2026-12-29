---
agent: security-reviewer
timestamp: "2026-12-29T20:28:13+07:00"
date: "2026-12-29"
title: "Security Audit Pass 3 — Post-Agno/Dify Surface Hardening"
scope: "internal/router, internal/sandbox/snapshot, internal/redact, internal/approval, internal/factory/externalagent, internal/knowledge, internal/workspace/preview, cmd/gatewayd"
status: "pr_open"
pr: "119"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/119"
branch: "security/audit-pass3"
commit: "74f1f52"
summary: "Audited 502 changed files since Pass 2 (origin/main f95c7d8); closed 8 confirmed security findings (5 HIGH, 3 MEDIUM) including cross-tenant deny-rule & AgentFS fallthrough/IDOR bugs, zstd decompression bomb + symlink restore, non-atomic HITL/trace CAS races, and outbound SSRF/redirect gaps — all backed by race-clean regression tests. Pending independent live-verifier red-team sign-off."
---

# AEGIS Security Audit Pass 3 — Post-Agno/Dify Remediation

- **Audit Baseline:** `origin/main` @ `f95c7d8` (delta of 502 files since Security Pass 2 `56b2b99`, spanning Agno Stages 1–4 and Dify patterns `DF-01..DF-25`).
- **Branch:** `security/audit-pass3`
- **Verification Status:** Pending independent `live-verifier` red-team sign-off.

## 1. Confirmed Findings & Remediations

| ID | Severity | File:Line | Attack Vector | Fail-Closed Fix | Regression Test |
|---|---|---|---|---|---|
| **SEC3-1** | **HIGH** | `internal/router/authz_policy.go:175-219` | `GET/POST/DELETE /api/v1/workspaces/:ws/authz/rules` checked only `authz.RequireAdminFlag`: a scoped admin in `ws_a` could read/inject/delete deny rules in `ws_b`; an agent principal carrying `AdminFlag` could delete deny rules blocking itself; `audit.workspace_id` was unset. | Added `requireRuleAdmin` enforcing `p.Kind == auth.KindHuman` (`403 human_required`), explicit `p.HasWorkspaceAccess(ws)` (`404 workspace_not_found`), and `c.Locals("audit.workspace_id", ws)` on all 3 handlers. | `TestSEC3_1_AuthzRulesCrossTenantAndAgentSelfUnlockBlocked` |
| **SEC3-2** | **HIGH** | `internal/sandbox/snapshot/snapshot.go:115-169` | `Manager.Restore` bounded only the compressed stream (`io.LimitReader(r, maxBytes+1)`), leaving decompressed `io.Copy(f, tr)` completely unbounded (zstd decompression bomb -> host disk exhaustion); silently skipped symlink/hardlink entries without failing closed and did not verify pre-existing symlinks along `target` before `os.OpenFile`. | Enforced both compressed (`limitCheckReader`) and decompressed (`decompBudget`, default 256 MiB) byte limits plus entry-count ceiling (`10000`), returning `ErrSnapshotLimit` and removing partial files; rejected `tar.TypeSymlink`/`tar.TypeLink` and added `ensureNoSymlinkPrefix` via `os.Lstat` before creating dirs/files. | `TestSnapshotRestoreBlocksDecompressionBomb`, `TestSnapshotRestoreBlocksSymlinkEntries` |
| **SEC3-3** | **HIGH** | `internal/router/external_agent_routes.go:46-55`, `internal/router/dify_eval_trace_hitl_routes.go:41-76,150-281` | (a) `GET /external-agents/reconcile/pending` returned pending invocations across all tenants without filtering by `p.Workspaces`. (b) `POST /eval/agent-4rubric/score` executed `UPDATE scorer_results ... WHERE id = $1` with no workspace check and allowed `KindAgent` admins to overwrite rubric scores. (c) `POST /hitl/forms` accepted cross-tenant `approval_id` without verifying `approvals.workspace_id`; `POST /hitl/forms/:id/submit` and `POST /system/traces/deliveries/:id/{retry,mark-stale}` performed non-atomic `SELECT`->`UPDATE` without status CAS and discarded `Exec` errors/`RowsAffected()`. | (a) Filtered `reconcile/pending` by `p.HasWorkspaceAccess(inv.WorkspaceID)`. (b) Rejected `p.Kind != auth.KindHuman` (`403`) and scoped `scorer_results` update to `($5::boolean OR workspace_id = ANY($6::text[]))`. (c) Verified `approvals (approval_id, workspace_id)` before creating HITL forms (`404 approval_not_found`), enforced `p.HasWorkspaceAccess`, added atomic `WHERE id = $1 AND status = ...` CAS + error/row-count checks (`409` on race). | `TestSEC3_3a_ExternalAgentsReconcilePendingTenantScoped`, `TestSEC3_3b_Eval4RubricBlocksAgentAndHITLBlocksCrossTenant` |
| **SEC3-4** | **HIGH** | `internal/redact/ssrf_guard.go:19-114`, `internal/approval/notifier.go:33-75`, `internal/router/file_scan.go:84`, `internal/knowledge/rerank.go:164` | (a) `ValidatePublicHTTPURL` permitted `u.User != nil` (userinfo smuggling) and omitted `240.0.0.0/4`; `NewSSRFSafeHTTPClient` dialer did not reject `.localhost`/`.local`/`.internal` before DNS lookup. (b) `approval.WebhookNotifier` used bare `&http.Client{Timeout: 10s}` — followed 3xx redirects carrying `X-AEGIS-Signature` HMAC webhooks with no SSRF dialer. (c) `HTTPFileScanner.Scan` and `HTTPReranker.Rerank` fallback clients (`client == nil`) omitted `CheckRedirect -> http.ErrUseLastResponse`, leaking `Authorization: Bearer` tokens on 3xx redirects. | (a) Added `240.0.0.0/4`, `IsBlockedHost`, `ValidatePublicHTTPURLSyntax` (rejecting `u.User != nil`), and `NewSSRFSafeHTTPClientWithAllowedLoopback` (blocking all redirects & non-public IPs while allowing only exact operator-configured loopback `host:port`). (b) Hardened `WebhookNotifier` with `NewSSRFSafeHTTPClientWithAllowedLoopback`, URL syntax validation, `DoSensitiveHTTP`, and bounded response drain. (c) Added `CheckRedirect -> http.ErrUseLastResponse` to fallback clients in `file_scan.go` and `rerank.go`. | `TestValidatePublicHTTPURL_SSRF`, `TestWebhookNotifierBlocksRedirectsAndMetadataSSRF`, `TestSEC3_4_FileScannerFallbackClientBlocksRedirect`, `TestHTTPRerankerFallbackClientBlocksRedirect` |
| **SEC3-5** | **HIGH** | `internal/workspace/preview/types.go:93-98`, `internal/workspace/preview/service.go:134-201` | Preview proxy default `doer()` used bare `&http.Client{Timeout: 15s}` (followed 3xx redirects to internal/metadata endpoints, no dial-time IP guard); `validUpstreamURL` missed `172.16/12`, `100.64/10`, `0.0.0.0/8`, `169.254/16`, `224/4`, `240/4`, IPv6 `fc00::/7`, `fe80::/10`, `::ffff:127.0.0.1`, `.localhost`; `io.ReadAll(resp.Body)` was unbounded; path check missed `%2e%2e` and CRLF. | Hardened default `doer()` with dial-time `redact.IsBlockedIP` guard, `redact.SafeTransport`, and `CheckRedirect -> http.ErrUseLastResponse`; updated `validUpstreamURL` to use `redact.IsBlockedIP` + `.localhost` block (preserving registered `.internal` sandbox upstreams); added `url.PathUnescape` traversal/CRLF rejection and `redact.ReadBounded(..., 16 MiB)`. | `TestPreviewSSRFBlocklistRedirectsAndEncodedTraversal` |
| **SEC3-6** | **MEDIUM** | `internal/factory/externalagent/service.go:74-121,185-269` | `CreateCtx` and `SaveConnectionCtx` persisted arbitrary `endpointURL` (including `file://`, `169.254.169.254`, `100.64.0.1`, `user:pass@host`) and arbitrary plaintext `secret_ref` strings without prefix validation. | Enforced `redact.ValidatePublicHTTPURLSyntax` (when `!AllowPrivateForTest`) and `validSecretRef` (`vault:`/`env:`/`kms:` prefix required when non-empty) on both `CreateCtx` and `SaveConnectionCtx`. | `TestExternalAgentCreateAndSaveRejectSSRFAndPlaintextSecretRef` |
| **SEC3-7** | **HIGH** | `internal/router/agentfs_routes.go:56-160`, `cmd/gatewayd/wire_agentfs.go:13-33` | Two compounding bugs in `/api/v1/workspaces/:ws/agent-files`: (1) `resolve(c)` returned `c.Status(...).JSON(...)` which evaluates to `error == nil` in Fiber v3, causing denied requests (`401`/`403`/`404`) to **fall through** and still execute `d.Store.List/Read/Write/Search`! (2) `scope=workitem` trusted raw query param `work_item_id` without verifying workspace ownership or checking AG-22 deny rules on the work item's factory. | Refactored `resolve(c)` to return `(auth.Principal, agentfs.ResolvedSpace, bool)` so denied requests terminate immediately with zero DB calls; added `WorkItemLookup` (wired to Postgres `work_items (id, workspace_id)` in `cmd/gatewayd/wire_agentfs.go`, failing closed `404` if missing/unwired), enforced AG-22 `DefaultPolicyEngine.CheckResource` on the owning factory, and rejected unknown `scope` values (`400`). | `TestSEC3_7_AgentFSWorkItemScopeFailClosedAndDenyRuleEnforced` (asserts `db.calls == 0`) |
| **SEC3-8** | **MEDIUM** | `internal/router/a2a_card.go:105-110` | `GET /api/v1/factories/:id/.well-known/agent-card.json` reflected unvalidated `c.Hostname()` into `supportedInterfaces[].url`, enabling Host / `X-Forwarded-Host` URL poisoning in A2A discovery cards. | Validated raw `Host` header (ignoring `X-Forwarded-Host`) against `validHostHeaderRe`, rejecting malformed hosts with `400 invalid_host`. | `TestSEC3_8_A2ACardRejectsMalformedHostAndIgnoresForwardedHost` |

## 2. Clean Areas Audited (No Defects Found)

- `admin-console/src/components/Markdown.tsx`, `StageOutputInspector.tsx`, and repo-wide `dangerouslySetInnerHTML` scan (only `EventStream.tsx:284` behind `sanitizeVisualCardHTML`).
- `internal/serviceaccount/{store,provider}.go` + `internal/router/{service_account_routes,service_account_scope}.go`: strict route/tool allowlist, human+admin management, SHA-256 token lookup, per-IP rate limiting, `Cache-Control: no-store`.
- `internal/knowledge/{metadata_filter,capability_broker}.go`, `internal/stream/sse.go`, `internal/sandbox/landlock/landlock_linux.go`, `cmd/aegis-runner/main.go`, `node-daemon/{change_export,session_replay}.mjs`, `node-daemon/executors/{trusted_repo,workitem_workspace}.mjs`.

## 3. Deferred Hardening Recommendations

1. **Postgres Integration Coverage for `scorer_results` & `human_input_forms` CAS (`SEC3-3`):** Once local Postgres applies migrations `0064`–`0078` (or via independent `live-verifier` on a freshly migrated PG container), run live concurrent double-submit tests on `POST /api/v1/hitl/forms/:id/submit` and cross-tenant `UPDATE scorer_results` checks against real Postgres.
2. **A2A AgentCard Canonical Public Base URL:** Consider allowing operators to pin `AEGIS_PUBLIC_BASE_URL` for `a2a_card.go` behind reverse proxies so `Host` never needs to be derived from inbound requests in multi-hop deployments.

## 4. Exact Verification Results (Worktree `C:\AEGIS__sec-pass3`)

- `go vet ./...` — **PASS**
- `go build ./...` — **PASS**
- `go build -tags nats ./cmd/gatewayd` — **PASS** (temp binary removed)
- `go test -race -count=1` (with clean unit-test env `AEGIS_TEST_PG=`):
  - `./internal/router/...` — **PASS** (`10.687s`, including all 6 `TestSEC3_*` tests)
  - `./cmd/gatewayd/...` — **PASS** (`8.687s`)
  - `./internal/sandbox/...` — **PASS** (`snapshot 1.676s`)
  - `./internal/redact/...` — **PASS** (`2.204s`)
  - `./internal/approval/...` — **PASS** (`38.125s`)
  - `./internal/factory/externalagent/...` — **PASS** (`2.128s`)
  - `./internal/knowledge/...` — **PASS** (`2.428s`)
  - `./internal/workspace/preview/...` — **PASS** (`2.037s`)
  - `./internal/agentfs/...` — **PASS** (`7.085s`)
  - `./tests/authz/...`, `./tests/trust/...`, `./tests/chaos/...` — **PASS**
- `node --test tests/integration/{env_allowlist,secret_scrub,tool_policy,f20_high_node_failclosed}_test.mjs` — **46/46 PASS**
- `node tests/integration/load_bearing_rules_test.mjs` — **2/2 PASS**
- `node tests/qa/f18_f20_contract_gate.mjs` — **PASS=181 FAIL=0 WARN=0**
- `node tests/lint/no_direct_broker_calls.mjs` — **R14 OK**
- `bash tests/lint/no_dangerous_flags.sh` & `bash tests/lint/mcp_schema_clean.sh` — **S1 OK**, **S11 OK**
