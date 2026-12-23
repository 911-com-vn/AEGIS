---
displayName: Nightly triage
enabled: true
worker: foreman
triggers:
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: "0 3 * * *"
  - provider: github
    event: pull_request_opened
    filter:
      action:
        - opened
---

Triage the new pull requests and summarise the backlog for the human reviewer.
