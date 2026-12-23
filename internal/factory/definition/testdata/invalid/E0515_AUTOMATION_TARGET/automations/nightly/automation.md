---
displayName: Nightly triage
worker: foreman
stage: spec
triggers:
  - provider: github
    event: pull_request_opened
---

Triage the incoming pull request.
