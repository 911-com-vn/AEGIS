---
agent: security-reviewer
timestamp: "2026-12-28T23:10:00+07:00"
date: "2026-12-28"
title: "Security Hardening & Red-Team Remediation (Pass 2)"
scope: "internal/router/, internal/factory/integration/, cmd/gatewayd/, admin-console/src/lib/visual_card.ts"
status: "pr_open"
pr: "97"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/97"
branch: "security/audit-pass2"
commit: "84175b8"
summary: "Closed all 8 independent red-team findings (LV-SEC-1 through LV-SEC-8: 3 HIGH, 1 MEDIUM-HIGH, 3 MEDIUM, 1 LOW-MEDIUM) with fail-closed regression tests; 10/10 Go -race, 42/42 Node security, 181/181 F18-F20, R14/S1/S11, and XSS fuzzer 100% GREEN."
---

# AEGIS Security Hardening & Red-Team Remediation Report (Pass 2)

- **Triggered By:** Independent `live-verifier` red-team audit ([2026-12-28_2258_security_reviewer_independent_review.md](../live-verifier/2026-12-28_2258_security_reviewer_independent_review.md))
- **Base Commit:** `origin/main` @ `1cbd8e3`
- **Branch:** `security/audit-pass2`
- **Shipped Migrations Touched:** `0` (Rule R7 intact)

## 1. Remediated Findings (`LV-SEC-1` → `LV-SEC-8`)

| ID | Severity | File:Line | Attack Vector | Fail-Closed Fix | Regression Test |
|---|---|---|---|---|---|
| **LV-SEC-1** | **HIGH** | `internal/router/org_members_teams_routes.go`, `org_grants_routes.go`, `org_hierarchy_invites_routes.go`, `cmd/gatewayd/wire_org.go` | Any regular human workspace viewer/operator could self-promote to `owner`, grant permissions, create `default_role:"owner"` invites, mutate org chart, or approve join requests. | Added `isWorkspaceOrgAdmin(ctx, p, ws, memberStore)` requiring platform admin flag OR active workspace `owner`/`admin` membership on all Org mutation endpoints (`PUT/DELETE` members, teams, grants, interaction-permissions, org-chart, invites, join-request approve/reject). | `TestOrgMutations_RejectNonAdminWorkspaceMemberSelfEscalation` |
| **LV-SEC-2** | **HIGH** | `internal/router/privacy_identity_routes.go` | Omitting `work_item_id` on `POST /api/v1/internal/github-broker/credential` bypassed server-side low-trust lookup (`HTTP 200`); `lookup == nil` in standalone mode failed open on `GET/PUT /work-items/:id/privacy`. | Required non-empty `work_item_id` (`400 work_item_id_required`) and failed closed (`404 work_item_not_found`) when `lookup == nil` for non-admin principals across all 3 privacy/broker endpoints. | `TestPrivacyIdentityRoutes_RequiresWorkItemIDAndFailsClosedWithoutLookup` |
| **LV-SEC-3** | **HIGH** | `internal/factory/integration/registry.go` | `OutboundHTTP.client()` returned bare `&http.Client{Timeout: 10s}` while sending `Authorization: Bearer <token>` on F19 outbound calls — vulnerable to redirect-based token leakage and SSRF. | Replaced with pooled SSRF-safe default `*http.Client` using `CheckRedirect -> http.ErrUseLastResponse` and DNS-rebinding-safe `safeOutboundDialContext` blocking loopback, RFC1918, link-local/metadata, CGNAT `100.64.0.0/10`, `0.0.0.0/8`, multicast, and IPv6 ULA (`fc00::/7`). | `TestOutboundHTTP_DefaultClientBlocksRedirectsAndSSRF` |
| **LV-SEC-4** | **MEDIUM-HIGH** | `internal/router/system_wiring_routes.go` | `GET/POST /api/v1/branch-claims` exposed branch claims across all workspaces and allowed claiming arbitrary `owner_run_id` without run/workspace ownership verification. | Enforced `canAccessRun(c, d.Runs, ownerRunID)` on `POST /branch-claims` (`404 run_not_found`) and filtered `GET /branch-claims` items through `canAccessRun`. | `TestBranchClaims_EnforcesRunWorkspaceOwnership` |
| **LV-SEC-5** | **MEDIUM** | `internal/router/artifact_comments_chat_routes.go`, `cmd/gatewayd/wire_comments_chat.go`, `cmd/gatewayd/main.go` | `POST /artifacts/:id/comments` and `POST /factories/:id/chats` trusted caller-supplied `body.WorkspaceID` without confirming `:id` belonged to that workspace. | Added `ArtifactWorkspaceLookup` + `RegisterArtifactCommentsAndChatRoutesWithOwners`, wired `factoryStore` and Postgres `artifacts` lookup in `wire_comments_chat.go`, rejecting mismatched resource IDs with `404` stealth. | `TestCommentsAndChats_RejectWorkspaceMismatchOnVictimResource` |
| **LV-SEC-6** | **MEDIUM** | `internal/router/runtime_recovery_routes.go`, `internal/router/http_router.go` | `runtime_recovery_routes.go` fell open (`"*"`) when `lookup == nil` in standalone mode; legacy `/admin/api/*` group lacked `audit.RecordMiddlewareFor` (R1/R3). | Failed closed (`404 work_item_not_found`) when `lookup == nil` for non-admin callers; attached `audit.RecordMiddlewareFor(ledger, authorityChain)` to `/admin/api/*`. | `TestRuntimeRecoveryNilLookup_AdminAPIAudit_AndNodeProbesAdmin` |
| **LV-SEC-7** | **MEDIUM** | `internal/router/workspace_f21_routes.go`, `internal/router/factory_quality_routes.go` | `f21IsBlockedIP` and `validateWatcherWebhookURL` missed CGNAT `100.64.0.0/10`, `0.0.0.0/8`, multicast/reserved, IPv6 ULA, `.localhost`, and `u.User != nil`. | Aligned `f21IsBlockedIP` with `webhooks/guard.go:blockedIP` and delegated `validateWatcherWebhookURL` IP checks to `f21IsBlockedIP` plus `.localhost` & userinfo rejection. | `TestSSRFGuards_BlockCGNATAndIPv6ULA` |
| **LV-SEC-8** | **LOW-MEDIUM** | `admin-console/src/lib/visual_card.ts`, `admin-console/tests/unit/visual_card.test.ts`, `internal/router/chat_connector_routes.go` | `visual_card.ts` permitted `<a target="_blank" rel="opener">` (reverse tabnabbing) and viewport-overlay Tailwind `class` tokens (`fixed inset-0 z-50`); `GET /nodes/probes` was unscoped across workspaces. | Rejected unsafe `rel` (e.g., `opener`) and unconditionally forced `rel="noopener noreferrer"` on every `<a>`; blocked viewport-hijacking `class` utilities (`fixed`, `absolute`, `sticky`, `inset-*`, `top/bottom/left/right-*`, `z-*`, `*-screen`, `opacity-0`, `pointer-events-*`); gated `GET /nodes/probes` on `authz.RequireAdminFlag`. | `admin-console/tests/unit/visual_card.test.ts` + Node v24 live fuzzer; `TestRuntimeRecoveryNilLookup_AdminAPIAudit_AndNodeProbesAdmin` |

## 2. Exact Verification Results
- `go vet ./...`, `go build ./...`, `go build -tags nats ./cmd/gatewayd`: **PASS**
- `go test -race -count=1` (10 packages: `router`, `factory/integration`, `integration/github`, `integration/pgsource`, `org`, `webhooks`, `gatewayd`, `tests/authz`, `tests/trust`, `tests/chaos`): **PASS 10/10**
- Node security suites (`env_allowlist`, `secret_scrub`, `tool_policy`, `f20_high_node_failclosed`): **PASS 42/42**
- `node tests/integration/load_bearing_rules_test.mjs`: **PASS 2/2**
- `node tests/qa/f18_f20_contract_gate.mjs`: **PASS 181/181 (`FAIL=0 WARN=0`)**
- `node tests/lint/no_direct_broker_calls.mjs`: **PASS (`R14 OK`)**
- `bash tests/lint/no_dangerous_flags.sh` (`S1`) & `bash tests/lint/mcp_schema_clean.sh` (`S11`): **PASS**
- Live Node v24 adversarial XSS/tabnabbing/UI-redress fuzzer on `visual_card.ts`: **PASS (10/10 unsafe rejected, 2/2 safe accepted with forced `rel="noopener noreferrer"`)**
