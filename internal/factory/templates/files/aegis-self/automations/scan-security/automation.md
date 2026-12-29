---
displayName: Adversarial security audit
enabled: true
stage: security_scan
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: scan-security
      cron: "23 18 * * 4"
---

Perform a deep adversarial security audit of AEGIS following the `security-audit` skill checklist.

1. Start with recent changes (`git log -n 25 --stat`) and trace real production wiring across `cmd/gatewayd/`, `internal/router/`, `internal/sandbox/`, `internal/factory/`, `internal/workspace/`, `node-daemon/`, and `admin-console/src/`.
2. Check for cross-tenant authorization bypasses, missing `KindHuman`/admin gates, Fiber handler fallthroughs, non-atomic SQL state transitions (missing CAS), archive decompression/symlink bugs, outbound HTTP redirect/SSRF gaps, plaintext secret storage, Host header injection, and frontend sanitizer bypasses.
3. Cross-check `docs/agent-reports/security-reviewer/` so previously fixed findings are not duplicated.
4. Emit at most 3 verified findings in `outputs.findings` (targeting `stage: "fix"` for editable files outside `forbiddenPaths`), and summarize any findings inside `forbiddenPaths` for human operator review.
