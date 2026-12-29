---
name: security-audit
description: Adversarial fail-closed security audit checklist for AEGIS (Auth/RBAC, Tenant Isolation, Approval CAS, Sandbox/Egress, SSRF/Webhooks/DLP, SQL, and Frontend Sanitizers).
---

# AEGIS Security Audit Checklist (Read-Only Factory Worker)

Always inspect BOTH the core library AND its real production wiring in `cmd/gatewayd/`, `internal/router/`, `node-daemon/`, and `admin-console/src/`.

## 1. Auth, OIDC, RBAC & Tenant Isolation

- Verify OIDC fails closed when `AEGIS_OIDC_ISSUER` is unset unless `AEGIS_DEV_AUTH=1`.
- Verify every authenticated route group (`/api/v1/*`, `/admin/api/*`, `/preview/*`, `/api/v1/mcp/discover`) attaches `audit.RecordMiddlewareFor` (rules R1/R3) and sets `c.Locals("audit.workspace_id", ws)` on workspace-scoped mutations.
- Verify Org/Admin mutations enforce `isWorkspaceOrgAdmin` (platform admin OR active workspace `owner`/`admin`) and `p.Kind == auth.KindHuman` where agents must not self-escalate or delete deny rules.
- Verify workspace scoping (`p.HasWorkspaceAccess(ws)`, `canAccessWorkspace`, `canAccessRun`, `factoryReadable`) rejects cross-tenant reads/writes and mismatched resource-to-workspace IDs with uniform `404` (no existence oracle).
- Verify optional lookups/stores (`WorkItemLookup == nil`, `artifacts == nil`, `Runs == nil`) **fail closed** (`404`) rather than falling open.
- Verify Fiber v3 helper functions NEVER return `c.Status(...).JSON(...)` as an `error` sentinel (it returns `nil` on write success, causing fallthrough into DB handlers); return an explicit `bool` or non-nil sentinel error.
- Verify cluster-wide telemetry and operational mutation routes enforce `authz.RequireAdminFlag`.

## 2. Approval Broker, HITL & State-Machine CAS

- Verify agents and originating humans cannot self-approve (`decision_auth.go`) or submit HITL forms (`KindHuman` required).
- Verify `factory.improvement` cannot be minted via generic `POST /approvals` (F20-F3).
- Verify state transitions (`human_input_forms`, `trace_deliveries`, approvals) use atomic SQL CAS (`WHERE id = $1 AND status = $expected`) and check BOTH `err` and `tag.RowsAffected() == 0` (`409 Conflict`).
- Verify cross-resource links (e.g. `approval_id` on HITL forms) validate that the linked record belongs to the same `workspace_id`.

## 3. Sandbox, Archives, Credentials & Egress

- Verify tar/zip/zstd archive extraction bounds BOTH compressed and decompressed bytes plus entry count, rejects `TypeSymlink`/`TypeLink`, and checks existing path prefixes with `os.Lstat` against symlink targets.
- Verify `env_allowlist.mjs` never leaks ambient or cross-provider credentials.
- Verify `egressBroker` + Ed25519 workload binding fails closed for `self_improvement` (F20-F1) and disables `AEGIS_PRACTICE_DB_URL` (R25).
- Verify `sovereign` workspaces block cloud model routes (`worker/service.go`, `eval/judge.go`).
- Verify git execution in `node-daemon/` disables hooks (`core.hooksPath=/dev/null`, `core.fsmonitor=false`) and `blind_review` isolates prompt context and session history.

## 4. Webhooks, Outbound SSRF, DLP, SQL & Frontend Sanitizers

- Verify HMAC constant-time signature checks run on raw request bodies and empty secrets fail closed (`503`/`401`).
- Verify outbound replies and HTTP calls pass through `internal/redact` / `integration/dlp.go` before DB persist and before network send (R32).
- Verify every outbound `http.Client` (including fallback `if client == nil` branches) sets `CheckRedirect -> http.ErrUseLastResponse`, uses a DNS-rebinding-safe `DialContext`, blocks private/loopback/link-local/metadata `169.254.0.0/16`, CGNAT `100.64.0.0/10`, `0.0.0.0/8`, multicast/reserved `>=224`, IPv6 ULA `fc00::/7`, `.localhost`, and `u.User != nil`, and bounds response reads with `redact.ReadBounded`.
- Verify credential references allow only `vault:`, `env:`, or `kms:` prefixes (no plaintext values persisted).
- Verify SQL queries are parameterized (`$1`, `$2`, ...) and tenant-scoped (`WHERE workspace_id = ...`).
- Verify `Host` headers reflected into URLs (e.g. discovery cards) are validated against `validHostHeaderRe` and ignore `X-Forwarded-Host`.
- Verify frontend HTML/Markdown rendering avoids unsafe `dangerouslySetInnerHTML`, blocks reverse tabnabbing (`rel="noopener noreferrer"`), and blocks UI-redressing overlay classes (`fixed`, `absolute`, `inset-*`, `z-*`).

## 5. Prioritization Order During a Scan

1. Inspect recent commits (`git log -n 25 --stat`) to focus first on newly added routes, wiring files, HTTP clients, archive/file handlers, and frontend renderers.
2. Cross-check `docs/agent-reports/security-reviewer/` so already-remediated findings are skipped.
3. Verify each candidate finding end-to-end with `git grep` before emitting it with exact verbatim quotes.
