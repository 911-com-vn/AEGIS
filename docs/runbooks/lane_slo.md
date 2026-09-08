# AEGISLaneSLOViolated

## What it means

Lane p95 latency exceeded its SLO threshold for 15 minutes continuously:

- fast lane > 5s
- ops lane > 8s
- slow lane > 20m

This is the user-facing "everything is slow" signal.

## First 3 things to check

1. **Upstream LLM provider status** — go to the provider's status page
   (Anthropic / OpenAI / DeepSeek). Outages there are the most common
   cause of fast-lane SLO violation.
2. **`aegis_run_orphan_rate` companion panel** — if orphan rate is also
   elevated, the problem is at the dispatch layer (nodes offline). If
   orphan rate is normal, it's queue-bound (capacity).
3. **Per-dept view** — filter by `dept` on the dashboard. A single dept
   flooding is a fair-share / capacity issue; all depts slow is a
   shared upstream issue.

## How to mitigate

1. If single-dept slow: scale that dept's concurrency (raise lane
   budget in `internal/queue/scheduler.go`).
2. If all-depts slow + upstream down: enable
   `AEGIS_KNOWLEDGE=off` to skip knowledge retrieval (cuts latency);
   page users via /admin/approvals banner.
3. If queue saturation: spin up additional node(s) via the cluster
   controller (F9 standby wake).

## How to page

Page **platform** (`#aegis-platform` on Slack; primary: platform
oncall, secondary: platform secondary). Mention `lane=` label and
the breach window.
