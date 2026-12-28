---
agent: live-verifier
timestamp: "2026-12-28T22:58:00+07:00"
date: "2026-12-28"
title: "Independent Adversarial Security Verification of security-reviewer (Pass 1 PR #83 & Post-#83 Surface)"
scope: "PR #83 (20cb5fb vs e11a80b), cmd/gatewayd/ production wiring, live gatewayd.exe HTTP probes, 25-payload XSS fuzzer on visual_card.ts, Go/Node/S1/S11 security suites, and post-#83 attack surface (PRs #86, #88-#92) on HEAD f43619c"
status: "partial"
pr: "83"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/83"
branch: "e11a80b -> 20cb5fb -> f43619c"
commit: "f43619c"
summary: "Independent verification of PR #83: 5 VERIFIED_LIVE, 6 PARTIAL_DIFFERENCE, 0 UNVERIFIED, 0 REGRESSION_OR_FALSE. All 9 reported bugs were genuine and fixed (19/19 XSS payloads blocked, 8/8 Go -race, 42/42 Node security, 181/181 F18-F20, S1/S11/R14 OK), but red-teaming uncovered 2 live bypass/escalation gaps (omitting work_item_id on /internal/github-broker/credential returns HTTP 200; non-admin human Org mutations allow self-promotion to owner) plus 5 sibling hardening gaps (OutboundHTTP missing CheckRedirect/SSRF, rel=opener, standalone lookup==nil fail-open, comment/chat workspace_id spoofing, CGNAT gap in f21IsBlockedIP & validateWatcherWebhookURL)."
---

# Independent Adversarial Security Verification of `security-reviewer` (Pass 1 — PR `#83`)

- **Reviewer Role:** Independent Read-Only Live Verification & Red-Team Audit (`live-verifier` protocol; 0 production/test files modified)
- **Timestamp:** `2026-12-28T22:58:00+07:00`
- **Target Audited:** `docs/agent-reports/security-reviewer/2026-12-28_1525_pass1_pr83.md` (PR `#83`, merged commit `20cb5fb`, parent `e11a80b`)
- **Live Verification Baseline:** `HEAD` @ `f43619c` — verified via live compiled `gatewayd.exe` HTTP probes on `127.0.0.1:18983`, 25-payload Node v24.13.1 XSS fuzzer against `visual_card.ts`, Go `-race` test suites, Node security & contract suites, and S1/S11/R14 linters.

---

## 1. Claimed vs Independently-Verified Scorecard

| # | Item / PR `#83` Claim | Author Claim | Independent Live-Verified Result | Verdict |
|---|---|---|---|---|
| 1 | **Diff Fidelity & R7 Compliance:** `22 files changed, +752/-60`, 0 migrations touched | Pass 1 (`20cb5fb`) | `git show --shortstat 20cb5fb` = exact `22 files changed, 752 insertions(+), 60 deletions(-)`; `git show --name-only 20cb5fb -- db/migrations/` = empty (0 migrations touched) | `VERIFIED_LIVE` |
| 2 | **Production Wiring (`cmd/gatewayd/`):** Hardened handlers wired with real lookups/stores | Pass 1 (`20cb5fb`) | `cmd/gatewayd/main.go:1203-1212` wires all 7 route groups (`wire_mcp_governance.go`, `wire_comments_chat.go`, `wire_chat_connectors.go`, `wire_privacy_identity.go`, `wire_runtime_recovery.go`, `wire_skills_bundle.go`, `wire_org.go`) with `opsPool` / `factoryStore` / `auditLedger` | `VERIFIED_LIVE` |
| 3 | **#1 CRITICAL — Stored XSS (`visual_card.ts`, `EventStream.tsx`)** | Strict allowlist sanitizer + `rel="noopener noreferrer"` | Pre-`#83` `e11a80b` had 3-token denylist (confirmed vulnerable). Live 25-payload Node v24 fuzzer on `f43619c`: **19/19 XSS & mXSS payloads blocked** (`safe: false, out: ""`). **Minor bypasses found:** `<a href="https://evil.com" target="_blank" rel="opener">` passes with `rel="opener"` intact (reverse tabnabbing); arbitrary Tailwind `class="fixed inset-0 z-50"` allowed (UI redressing) | `PARTIAL_DIFFERENCE` |
| 4 | **#2 CRITICAL — Invite Privilege Escalation, Principal Spoof & Atomic Join CAS** | Bound `principal_id`, rejected agent-as-human, atomic CAS | Live `gatewayd.exe` returned `HTTP 403` on spoofed `principal_id` and `HTTP 400` on invalid `request_type`; Postgres `ReviewJoinRequest` uses `WHERE ... AND status = 'pending_approval'` + `pgx.ErrNoRows -> ErrJoinAlreadyFinal`. **Residual HIGH gap:** sibling Org mutations (`POST /workspaces/:ws/invites`, `PUT /workspaces/:ws/members/:principalId`, `PUT /workspaces/:ws/principals/:id/grants`, `POST /join-requests/:id/approve`) only check `KindHuman` + `HasWorkspaceAccess(ws)` without workspace `owner`/`admin` role check — any human member can self-promote to `owner` (under-classified as "Deferred Hardening #1") | `PARTIAL_DIFFERENCE` |
| 5 | **#3 HIGH — Low-Trust GitHub Broker & Private Work Item ACL** | Authoritative strictest-tier-wins + `CanAccessWorkItem` | Live `gatewayd.exe` returns `403` for `trust_tier:"low"` and unknown `"SUPER"`, `400` for invalid privacy values. **Live bypass discovered:** sending `{"trust_tier":"standard"}` **without `work_item_id`** skips `store.Get(wiID)` and returns **`HTTP 200 ok: true`**! Also `if lookup == nil` in standalone/no-PG mode falls open on `GET/PUT /work-items/:id/privacy` | `PARTIAL_DIFFERENCE` |
| 6 | **#4 HIGH — Cross-Tenant Mutate-Before-AuthZ (`artifact_comments_chat_routes.go`)** | `SetCommentResolvedIf` checks `HasWorkspaceAccess` under lock | Confirmed atomic check before mutation on `PATCH /artifacts/:id/comments/:commentId`. **Sibling gap:** `POST /artifacts/:id/comments` (L259) and `POST /factories/:id/chats` (L335) check `p.HasWorkspaceAccess(body.WorkspaceID)` but never verify `:id` (artifact/factory) actually belongs to `body.WorkspaceID` | `PARTIAL_DIFFERENCE` |
| 7 | **#5 HIGH — Multi-Tenant IDOR Across Skills Studio (`skills_bundle_routes.go`)** | `HasWorkspaceAccess` on all 7 routes + `SkillFactoryLookup` | Confirmed all 7 tenant routes enforce `HasWorkspaceAccess`; `GET /factories/:id/workers/:worker/revisions` fails closed even if `factories == nil` (requires `HasAdminFlag`); `POST /factories/export-zip` blocks zip-slip `../../etc/passwd` live (`HTTP 400`) | `VERIFIED_LIVE` |
| 8 | **#6 HIGH — MCP/Chat Leakage, Node Probe Forgery & Agent Budget-Resume** | Workspace filters on reads, `RequireAdminFlag` on probes, `WorkItemLookup` + `KindHuman` on `/budget-resume` | Confirmed all PR `#83` guards & wiring (`opsPool -> workitem.NewPostgresStore`). **2 minor gaps:** `GET /nodes/probes` (L102) returns probes across all tenants unscoped; `runtime_recovery_routes.go:50` returns `p, "*", true` when `lookup == nil` (fail-open in standalone no-PG mode) | `PARTIAL_DIFFERENCE` |
| 9 | **#7 HIGH — Path Traversal in `LocalSkillLibrary.Publish`** | `validateLocalSkillID` + `filepath.Rel` root containment | Confirmed strict allowlist (`[A-Za-z0-9_.-]`, rejects leading `.`, `..`, `/`, `\`, `:`, null bytes) + `filepath.Rel` check; `internal/factory/worker` passes `-race`. (In no-PG standalone `gatewayd`, `system_wiring_routes.go` is unmounted -> `404`) | `VERIFIED_LIVE` |
| 10 | **#8 HIGH — Fail-Open Preview Ticket Revocation & Replay Store Errors** | `503 Service Unavailable` on `IsRevoked`/`Consume` errors | Verified verbatim in `preview_ticket.go:251-265`: both error paths return `503` (`preview.ticket_store_unavailable`); regression test passes `-race` | `VERIFIED_LIVE` |
| 11 | **#9 MEDIUM — Outbound Webhook Redirect Following (`webhooks/service.go`)** | `CheckRedirect -> http.ErrUseLastResponse` | Verified `webhooks/service.go:47-49` + `guard.go` DNS-rebinding-safe `SafeTransport` (blocks RFC1918, loopback, link-local, metadata, CGNAT `100.64.0.0/10`, IPv6 ULA). **Sibling gap found:** `internal/factory/integration/registry.go:127` (`OutboundHTTP.client()`) returns bare `&http.Client{Timeout: 10 * time.Second}` with **NO `CheckRedirect`** and **NO SSRF `SafeTransport`**, even though it transmits `Authorization: Bearer <token>` on custom adapters | `PARTIAL_DIFFERENCE` |

**Summary Tally:** `5 VERIFIED_LIVE`, `6 PARTIAL_DIFFERENCE`, `0 UNVERIFIED`, `0 REGRESSION_OR_FALSE`.
Every vulnerability reported by `security-reviewer` was real and its targeted attack vector was genuinely fixed, but adversarial red-teaming uncovered **2 active bypass/escalation gaps** and **5 sibling hardening gaps** that warrant a Security Pass 2.

---

## 2. Red-Team Bypass Matrix

### 2.1 Live 25-Payload XSS Fuzzer (`admin-console/src/lib/visual_card.ts`, Node v24.13.1)

| Category | Payloads Tested | Result |
|---|---|---|
| Script / Tag / Handler XSS (19 payloads) | `<iframe srcdoc>`, `<svg><animate onbegin>`, `<img onerror>`, `java&#x09;script:`, `&#106;avascript:`, unquoted `href=javascript:`, mixed-case `JaVaScRiPt:`, `data:text/html`, `vbscript:`, protocol-relative `//evil.com`, `<scr<script>ipt>`, `<!--><img onerror>`, `<a title=">"><script>`, `<details ontoggle>`, `style="background:url(javascript:)"`, `<button formaction>`, `<a xlink:href>`, `<math><mtext>...<style>` mXSS, duplicate `href` | **19/19 BLOCKED** (`safe: false, out: ""`) |
| Double-encoded entity inside `https://` `href` | `<a href="https://good.com/&quot; onclick=&quot;alert(1)">click</a>` | Safe: double-escaped to `&amp;quot;` inside quoted `href` (no attribute breakout) |
| **Reverse Tabnabbing (`rel` bypass)** | `<a href="https://evil.com" target="_blank" rel="opener">click</a>` | **BYPASS (LOW-MEDIUM):** `safe: true`, outputs `rel="opener"` unchanged (`visual_card.ts:108` only injects `noopener noreferrer` when `rel` is missing) |
| **UI Redressing (`class` injection)** | `<div class="fixed inset-0 z-50 bg-red-500">UI Redress</div>` | **BYPASS (LOW):** `safe: true`, arbitrary Tailwind layout/z-index classes allowed in `GLOBAL_ATTRS` |

### 2.2 Live Compiled `gatewayd.exe` HTTP Probes (`127.0.0.1:18983`, `AEGIS_DEV_AUTH=1`, No-PG Standalone)

| Probe | Method & Path | Payload / Auth | Observed Live Response | Assessment |
|---|---|---|---|---|
| Unauthenticated hardened routes | `GET /api/v1/skills/foo/revisions`, `GET /api/v1/mcp/policies`, `POST /api/v1/invites/badtok/accept`, `POST /api/v1/nodes/n1/probes`, `POST /api/v1/skills/library` | None (or invalid `Bearer dev`) | **HTTP 401** on all 5 | **PASS** (Even under `AEGIS_DEV_AUTH=1`, static `Bearer dev` is rejected; HMAC dev token required) |
| Invite principal spoofing | `POST /api/v1/invites/badtok/accept` | Valid dev token + `{"request_type":"human","principal_id":"victim_admin"}` | **HTTP 403** | **PASS** (PR `#83` fix enforced live) |
| Invite invalid `request_type` | `POST /api/v1/invites/badtok/accept` | Valid dev token + `{"request_type":"superadmin"}` | **HTTP 400** | **PASS** |
| GitHub broker `trust_tier: "low"` / `"SUPER"` | `POST /api/v1/internal/github-broker/credential` | Valid dev token + `{"trust_tier":"low"}` / `{"trust_tier":"SUPER"}` | **HTTP 403** on both | **PASS** |
| **GitHub broker omitted `work_item_id`** | `POST /api/v1/internal/github-broker/credential` | Valid dev token + `{"trust_tier":"standard"}` (no `work_item_id`) | **HTTP 200** `{"ok":true,"actor_id":"usr_dev_admin",...}` | **BYPASS (HIGH):** Omitting `work_item_id` skips server-side `store.Get(wiID)` low-trust lookup |
| Privacy invalid enum values | `PUT /api/v1/work-items/wi_1/privacy` | `{"visibility":"public_all"}` / `{"trust_tier":"godmode"}` | **HTTP 400** on both | **PASS** |
| Export-zip path traversal | `POST /api/v1/factories/export-zip` | `{"files":{"../../etc/passwd":"x"}}` | **HTTP 400** | **PASS** (`ErrZipPathTraversal`) |

---

## 3. Blind-Spot & Post-PR `#83` Security Findings (Ranked for Security Pass 2)

| ID | Severity | File:Line | Vulnerability / Bypass Description |
|---|---|---|---|
| **LV-SEC-1** | **HIGH** | `internal/router/org_members_teams_routes.go:40-50`, `org_grants_routes.go:75`, `org_hierarchy_invites_routes.go:138,266` | **Horizontal/Vertical Privilege Escalation in Org Management:** `requireHumanOrgAdmin` checks ONLY `p.Kind == auth.KindHuman` + `HasWorkspaceAccess(ws)` without verifying workspace `owner`/`admin` role (or `authz.HasAdminFlag`). Any human viewer/operator in `ws` can call `PUT /workspaces/:ws/members/:self` with `role:"owner"`, grant themselves any permission, or mint `default_role:"owner"` invites and approve agent join requests. (Listed as "Deferred #1" in Pass 1 report, but directly exploitable.) |
| **LV-SEC-2** | **HIGH** | `internal/router/privacy_identity_routes.go:180-210` | **GitHub Broker Low-Trust Bypass via Empty `work_item_id`:** When `body.WorkItemID == ""` and `body.TrustTier == "standard"` (or empty), the server skips `store.Get(wiID)` and returns `HTTP 200 ok: true`. Low-trust workloads should be required to bind a verified `work_item_id` (or fail closed when `work_item_id` is omitted). Also fail-open when `lookup == nil` in standalone mode on `GET/PUT /work-items/:id/privacy`. |
| **LV-SEC-3** | **HIGH** | `internal/factory/integration/registry.go:123-128,158-170` | **F19 `OutboundHTTP` Missing `CheckRedirect` & SSRF Transport:** `OutboundHTTP.client()` returns bare `&http.Client{Timeout: 10 * time.Second}` while attaching `Authorization: Bearer <token>` on custom integration replies/calls — vulnerable to redirect-based bearer token leakage and SSRF to private/metadata IPs (unlike `webhooks/service.go` fixed in PR `#83`). |
| **LV-SEC-4** | **MEDIUM-HIGH** | `internal/router/system_wiring_routes.go:752-805` | **Unscoped `GET/POST /api/v1/branch-claims`:** Any authenticated caller can read branch claims across all workspaces (`GET`) and claim arbitrary `(repo, branch, owner_run_id)` without workspace or run ownership verification (`DELETE` requires admin, `POST` does not). |
| **LV-SEC-5** | **MEDIUM** | `internal/router/artifact_comments_chat_routes.go:240,320` | **Unverified Resource-to-Workspace Binding on Comments/Chats:** `POST /artifacts/:id/comments` and `POST /factories/:id/chats` trust `body.WorkspaceID` without checking that `:id` belongs to `body.WorkspaceID`. |
| **LV-SEC-6** | **MEDIUM** | `internal/router/runtime_recovery_routes.go:50`, `internal/router/http_router.go:640` | **(a)** `runtime_recovery_routes.go:50` returns `p, "*", true` when `lookup == nil` (fail-open in standalone mode; should match `skills_bundle_routes.go` and require `HasAdminFlag`). **(b)** Legacy `/admin/api/*` group (`http_router.go:640`) still lacks `audit.RecordMiddlewareFor` (R1/R3 gap). |
| **LV-SEC-7** | **MEDIUM** | `internal/router/workspace_f21_routes.go:1110`, `internal/router/factory_quality_routes.go:56-75` | **Incomplete SSRF IP/DNS Validation:** Both `f21IsBlockedIP` and `validateWatcherWebhookURL` (added in PR `#86`) omit CGNAT `100.64.0.0/10` (and `validateWatcherWebhookURL` does not resolve DNS or check IPv6 ULA; currently config-only since no runtime HTTP sender invokes `MetricsWebhookURL` yet). |
| **LV-SEC-8** | **LOW-MEDIUM** | `admin-console/src/lib/visual_card.ts:108,8`, `internal/router/chat_connector_routes.go:102` | **(a)** `visual_card.ts` permits `<a target="_blank" rel="opener">` (should ALWAYS force/overwrite `rel="noopener noreferrer"` on `<a>`) and arbitrary Tailwind `class` values (`fixed inset-0 z-50`). **(b)** `GET /nodes/probes` returns probe reports unscoped across workspaces. |

### Post-PR `#83` Surface Audited Clean (`#86`, `#88`–`#92`)
- **`internal/router/factory_quality_routes.go` (`#86` + `#92` `fqScopedQuery`):** **PASS (0 SQLi, strict RBAC).** `fqScopedQuery` only concatenates hardcoded static SQL with parameterized `$1`/`$2`/`$3` arguments; every mutation enforces `requireHumanAdmin` (`KindAgent` rejected + `HasAdminFlag`) + `verifyFactoryOwnership`.
- **`node-daemon/executors/verify_commands.mjs` (`#86` + `#88` async spawn):** **PASS.** `runRedBeforeGreenAfterAsync` & `runTamperProofRiskSortAsync` validate `isSafeGitRef`, pass `SAFE_GIT` (`core.hooksPath=/dev/null`, `core.fsmonitor=false`), enforce symlink + `realpath` containment, and strip ambient secrets via `buildCleanVerifyEnv`.
- **`node-daemon/preflight.mjs` & `daemon.mjs` (`#91` image probe cache):** **PASS.** `docker image inspect` uses argv array (`spawnSync('docker', ['image', 'inspect', image])`, `shell: false`), zero shell interpolation, positive-only cache preserving R8 fail-fast.

---

## 4. Live Security Test & Linter Verification (`HEAD f43619c`)

- `go test -race -count=1` (8 packages: `internal/router`, `internal/org`, `internal/factory/worker`, `internal/workspace/webhooks`, `cmd/gatewayd`, `tests/authz`, `tests/trust`, `tests/chaos`): **PASS 8/8**
- `node --test tests/integration/{env_allowlist,secret_scrub,tool_policy,f20_high_node_failclosed}_test.mjs`: **PASS 42/42** *(note: Pass 1 report stated `44/44`, which matches `42` security tests + `2` `load_bearing_rules_test.mjs`)*
- `node tests/qa/f18_f20_contract_gate.mjs`: **PASS 181/181 (`FAIL=0 WARN=0`)**
- `node tests/lint/no_direct_broker_calls.mjs`: **PASS (`R14 OK`)**
- `bash tests/lint/no_dangerous_flags.sh`: **PASS (`S1 OK`)**
- `bash tests/lint/mcp_schema_clean.sh`: **PASS (`S11 OK`)**
- `admin-console/src/lib/visual_card.ts` live 25-payload fuzzer (Node v24.13.1): **19/19 XSS blocked**, 2 minor hardening gaps (`rel="opener"`, `class` overlay). *(Note: `admin-console/node_modules` is not installed in `c:\AEGIS`, so Vitest CLI was skipped locally; `visual_card.ts` was verified directly via native Node v24 TypeScript execution.)*
