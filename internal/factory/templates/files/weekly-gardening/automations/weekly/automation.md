---
displayName: Weekly repo gardening scan
enabled: false
worker: foreman
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: weekly-gardening
      cron: "0 9 * * 0"
---
Run the weekly read-only gardening scan and draft up to 5 small cleanup tickets without editing code.
