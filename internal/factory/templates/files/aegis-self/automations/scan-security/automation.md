---
displayName: Scan for unsafe input
enabled: true
stage: scan
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: scan-security
      cron: "23 18 * * 4"
---

Look for input that is used without a check: missing permission checks on routes, paths, queries and commands built from input, and requests to addresses that a user chose.
