---
name: security-reviewer
description: >-
  Use this skill when the user asks for a security review, threat audit, or
  vulnerability remediation in AEGIS (OIDC/AuthZ, Audit R1/R3, Approval Broker,
  Sandbox/Egress/DLP, Webhooks, SSRF, SQLi, or F18-F21 security invariants)
  with verified fixes on a PR branch.
---

# AEGIS Security Review & Remediation Playbook

## 1. Attack Surface Checklist (Trace Production Wiring End-to-End)

Always inspect BOTH the core library AND its actual wiring in `cmd/gatewayd/` and `node-daemon/daemon.mjs`:

1. **Auth, OIDC, RBAC & Tenant Isolation (`cmd/gateway/`, `internal/auth/`, `internal/authz/`, `internal/router/`):**
   - Verify OIDC fails closed when `AEGIS_OIDC_ISSUER` is unset unless `AEGIS_DEV_AUTH=1`.
   - Verify EVERY authenticated group (`/api/v1/*`, `/admin/api/*`, `/preview/*`, `/api/v1/mcp/discover`) attaches `audit.RecordMiddlewareFor` (rules **R1/R3**) — no rogue `app.Group(...)` bypassing audit.
   - Verify Org Management mutations (`org_members_teams_routes.go`, `org_grants_routes.go`, `org_hierarchy_invites_routes.go`) enforce **`isWorkspaceOrgAdmin`** (platform admin OR active workspace `owner`/`admin`) — `KindHuman` + `HasWorkspaceAccess(ws)` alone is a privilege escalation bug.
   - Verify workspace scoping (`canAccessWorkspace`, `f21Scope`, `factoryLoad`, `canAccessRun`, `ArtifactWorkspaceLookup`) rejects cross-tenant access and mismatched resource-to-workspace IDs (`POST /artifacts/:id/comments`, `POST /factories/:id/chats`, `GET/POST /branch-claims`) with uniform `404` (no existence oracle).
   - Verify optional lookup/store parameters (`lookup == nil`, `factories == nil`, `artifacts == nil`, `Runs == nil`) **fail closed** (`404` unless `authz.HasAdminFlag(p)`) in standalone/no-PG mode — never fall open to `"*"`.
   - Verify security-sensitive broker endpoints require binding IDs (e.g., non-empty `work_item_id` on `POST /internal/github-broker/credential` so low-trust workloads cannot omit `work_item_id` to skip server-side trust checks).
   - Verify cluster-wide telemetry (`GET/POST /nodes/probes`) is gated on `authz.RequireAdminFlag`.
   - Verify principal suspension & session revocation are re-checked on `POST /runs`, `DispatchHandler`, and persisted fail-closed on Postgres.
2. **Approval Broker & Privilege Escalation (`internal/approval/`, `internal/router/approval.go`, `cmd/gatewayd/`):**
   - Verify agents and originating humans cannot self-approve (`decision_auth.go`).
   - Verify `factory.improvement` cannot be minted via generic `POST /approvals` (`F20-F3`).
   - Verify `UpdateWithHook` and `Consume` pass through ALL store wrappers (`gateHookedApprovalStore` -> `cardHookedApprovalStore` -> `PostgresApprovalStore`) atomically.
   - Verify `EscalationWorker` computes real `Approval.CreatedAt` age and enforces T+4h / T+24h auto-deny.
3. **Sandbox Isolation, Credentials & Egress (`node-daemon/`, `internal/factory/worker/`):**
   - Verify `env_allowlist.mjs` never leaks ambient secrets or cross-provider keys.
   - Verify `egressBroker` + Ed25519 workload token fails closed for `self_improvement` (`F20-F1`) and disables `AEGIS_PRACTICE_DB_URL` (`R25`).
   - Verify `sovereign` workspace blocks cloud model routes (`worker/service.go`, `eval/judge.go`).
   - Verify Docker container flags enforce `--read-only`, `--cap-drop=ALL`, non-root uid `10001`, `--pids-limit`, `--memory`, and valid egress allowlist.
   - Verify `verify_commands.mjs` strips credentials and disables git hooks (`core.hooksPath=/dev/null`, `core.fsmonitor=false`), and `blind_review` isolates both prompt context and `SessionID`.
4. **Webhooks, Outbound DLP, SSRF, SQL & Frontend Sanitizers (`internal/factory/integration/`, `internal/workspace/`, `internal/redact/`, `admin-console/src/`):**
   - Verify HMAC constant-time signature checks on RAW request body; empty secret fails closed (`503` / `401`).
   - Verify connection-bound `/webhooks/:source/:connection_id` and uniform `401` on bare `/webhooks/:source` (`F19-F4`).
   - Verify outbound replies & HTTP calls pass through `internal/redact` + `integration/dlp.go` before DB persist and before network send (`R32`).
   - Verify EVERY outbound `http.Client` (`webhooks/service.go`, `integration/registry.go` `OutboundHTTP`, `eval/judge.go`, `router_classifier.go`, `watcher`, `f21`) sets `CheckRedirect -> http.ErrUseLastResponse`, uses a DNS-rebinding-safe `DialContext`, and blocks RFC1918, loopback, link-local/metadata `169.254.0.0/16`, **CGNAT `100.64.0.0/10`**, `0.0.0.0/8`, multicast/reserved `>=224`, IPv6 ULA `fc00::/7`, `.localhost`, and `u.User != nil` (only exempting an explicit operator/E2E loopback `BaseURL` exact `host:port`, never redirects).
   - Verify `SecretRef` only allows `vault:`/`env:`/`kms:` prefixes (no raw plaintext secrets in DB).
   - Verify SQL queries are parameterized (`$1`, `$2`, ...) and tenant-scoped (`WHERE workspace_id = $1` / `factory_id = $1`).
   - Verify `ArtifactPreviewModal` iframe omits `allow-same-origin` and uses single-use JTI tickets (fail-closed `503` on Redis `IsRevoked`/`Consume` errors).
   - Verify HTML allowlist sanitizers (`admin-console/src/lib/visual_card.ts`) block not only XSS/mXSS, but also **reverse tabnabbing** (`rel="opener"` rejected; `rel="noopener noreferrer"` unconditionally emitted on every `<a>`) and **UI redressing** (viewport-overlay Tailwind `class` tokens like `fixed`, `absolute`, `inset-*`, `z-*`, `*-screen` rejected).

## 2. Remediation & Verification Workflow

1. Run `gitnexus_impact` on every symbol planned for security fixes.
2. Create isolated branch in a sibling worktree:
   `git fetch origin; git -c core.autocrlf=false worktree add -b security/<topic> C:\AEGIS__sec-<topic> origin/main`
3. Implement fail-closed fixes + **mandatory regression test** for every finding.
4. Run security verification gates:
   - `cmd /c "c:\go\bin\go.exe vet ./..."`, `build ./...`, and `build -tags nats -o %TEMP%\aegis-sec-nats.exe ./cmd/gatewayd` (clean up temp binary)
   - `cmd /c "c:\go\bin\go.exe test -race -count=1 ./tests/authz/... ./tests/trust/... ./tests/chaos/... <affected packages>"`
   - `node --test tests/integration/env_allowlist_test.mjs tests/integration/secret_scrub_test.mjs tests/integration/tool_policy_test.mjs tests/integration/f20_high_node_failclosed_test.mjs`
   - `node tests/qa/f18_f20_contract_gate.mjs`
   - `node tests/lint/no_direct_broker_calls.mjs`
   - `bash tests/lint/no_dangerous_flags.sh` (S1) & `bash tests/lint/mcp_schema_clean.sh` (S11)
5. Commit, push, and open PR with a finding table: `ID | Severity | File:Line | Attack Vector | Fix | Regression Test`. Note **"Pending independent `live-verifier` red-team sign-off"**; never write reports into `docs/agent-reports/live-verifier/`.

## 3. Mandatory Activity Report Archiving

Every run (including `audit_only` runs with 0 PRs) MUST archive its full report so the user can review activity by **time** and **agent type**:

1. Write `docs/agent-reports/security-reviewer/<YYYY-MM-DD>_<HHMM>_<slug>.md` with YAML frontmatter:
   ```yaml
   ---
   agent: security-reviewer
   timestamp: "YYYY-MM-DDTHH:MM:SS+07:00"
   date: "YYYY-MM-DD"
   title: "<Short run title>"
   scope: "<Packages / layers audited>"
   status: "pr_open" # merged | pr_open | audit_only | blocked
   pr: "<PR number or empty>"
   pr_url: "<GitHub PR URL or empty>"
   branch: "<Branch name or —>"
   commit: "<Short SHA or —>"
   summary: "<One-line summary of findings, severities, and fixes>"
   ---
   ```
2. Include Findings table, Deferred Hardening recommendations, and Exact Verification Results (never include secrets/tokens).
3. If working in a sibling worktree, save the report in the worktree (commit with PR) AND mirror it to `c:\AEGIS\docs\agent-reports\security-reviewer\`.
4. Run `node docs/agent-reports/rebuild-index.mjs` in `c:\AEGIS` (and in the worktree if present) to regenerate `docs/agent-reports/INDEX.md`.
