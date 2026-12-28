---
displayName: Scan for waste
enabled: true
stage: scan
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: scan-tidy
      cron: "23 18 * * 2,6"
---

Look for code that nothing uses, helpers that exist twice, documents that no longer match the code, and slow code on a path that runs often.
