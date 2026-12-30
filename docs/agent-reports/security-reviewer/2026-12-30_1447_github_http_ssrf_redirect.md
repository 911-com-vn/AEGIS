---
agent: security-reviewer
timestamp: "2026-12-30T14:47:00+07:00"
date: "2026-12-30"
title: "GitHub App Auth & REST Client SSRF/Redirect Hardening"
scope: "internal/factory/integration/github/ (wired via cmd/gatewayd/wire_publish.go)"
status: "pr_open"
pr: "141"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/141"
branch: "security/github-http-ssrf-redirect"
commit: "cdf8bec"
summary: "Closed HIGH-severity missing CheckRedirect, SSRF DialContext, userinfo rejection, and unescaped InstallationID interpolation in GitHub AppAuth.Token and Client.send default HTTP clients; verified with -race tests, S1/S11/R14/F18-F20 gates, and timed scripts/self-verify.sh changed (120.59s cold worktree)."
---

# AEGIS Security Review & Remediation Report

- **Base Commit:** `origin/main` @ `c188635`
- **Branch:** `security/github-http-ssrf-redirect`
- **PR:** [#141](https://github.com/911-com-vn/AEGIS/pull/141)
- **Commit:** `cdf8bec`
- **Shipped Migrations Touched:** `0` (Rule R7 intact)

## 1. Remediated Findings

| ID | Severity | File:Line | Attack Vector | Fail-Closed Fix | Regression Test |
|---|---|---|---|---|---|
| **SEC-GH-1** | **HIGH** | `internal/factory/integration/github/app_auth.go:146`, `internal/factory/integration/github/client.go:109` | Both `AppAuth.Token` and `Client.send` (wired into production via `cmd/gatewayd/wire_publish.go:githubFromEnv` with `Transport: nil`) fell back to bare `&http.Client{Timeout: ...}` with no `CheckRedirect` policy, no DNS-rebinding-safe SSRF `DialContext`, no `u.User` rejection, and unescaped `InstallationID` path interpolation while sending `Authorization: Bearer <RS256 App JWT>` / `<GitHub installation token>` and request bodies (replayed on 307/308 redirects). | Added `newSafeGitHubHTTPClient` delegating to `redact.NewSSRFSafeHTTPClientWithAllowedLoopback` (`CheckRedirect -> http.ErrUseLastResponse`, `redact.SafeTransport`, full IP blocklist including RFC1918, loopback, link-local/metadata `169.254.0.0/16`, CGNAT `100.64.0.0/10`, `0.0.0.0/8`, multicast/reserved, IPv6 ULA `fc00::/7`, `.localhost`, `.local`, `.internal`, `u.User != nil` rejected; exact `host:port` loopback permitted only for explicit loopback IP `BaseURL` E2E/test stubs, never redirects). Executed default calls via `redact.DoSensitiveHTTP`. Validated and `url.PathEscape`d `AppAuth.InstallationID`. | `TestAppAuthRefusesRedirectsAndDoesNotLeakJWT`, `TestClientRefusesRedirectsAndDoesNotLeakToken`, `TestGitHubDefaultClientBlocksSSRFAndUserinfo`, `TestAppAuthRejectsInvalidInstallationID` |

## 2. Verification & Timing Results

- `bash scripts/self-verify.sh changed`: **`120.59s` (`2m1s`)** wall-clock on fresh sibling worktree (cold Go build cache; correctly skipped Node & Admin Console; `go build` PASS, `go vet` PASS; all Go packages PASS except pre-existing Git Bash MSYS path-mangling issue in `internal/tls` `TestRevocationsFromScript` where `/CN=ca` becomes `C:/Program Files/Git/CN=ca`).
- `go test -race -count=1 ./internal/factory/integration/github/... ./internal/redact/...`: **PASS** (`3.462s` / `2.904s`)
- `go test -race -count=1 ./tests/authz/... ./tests/trust/... ./tests/chaos/...`: **PASS** (`5.213s` / `1.818s` / `5.247s`)
- `go build -tags nats ./cmd/gatewayd` (temp binary removed): **PASS** (`13s`)
- `node --test tests/integration/{env_allowlist,secret_scrub,tool_policy,f20_high_node_failclosed}_test.mjs`: **46/46 PASS** (`0.40s`)
- `node tests/qa/f18_f20_contract_gate.mjs`: **181/181 PASS (`FAIL=0 WARN=0`)**
- `node tests/lint/no_direct_broker_calls.mjs`: **R14 OK**
- `bash tests/lint/no_dangerous_flags.sh` (S1): **PASS**
- `bash tests/lint/mcp_schema_clean.sh` (S11): **PASS**

## 3. Deferred Observations / Notes

- **Other outbound `http.Client` candidate:** `internal/factory/worker/router_classifier.go:27` sets `CheckRedirect -> http.ErrUseLastResponse` but uses a plain `&http.Transport{...}` without `redact.NewSSRFSafeHTTPClient`. Consider hardening in a follow-up PR.
- **Windows Git Bash `self-verify.sh`:** Setting `MSYS_NO_PATHCONV=1` in `scripts/self-verify.sh` on MSYS/Git Bash would eliminate the false failure in `internal/tls` (`TestRevocationsFromScript`).
- **Pending independent `live-verifier` red-team sign-off.**
