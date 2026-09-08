# AEGISDeptBudgetExceeded

## What it means

A dept has consumed > 90% of its monthly budget (spec §22.1 metric
#15) and is on track to hit 100% within a few hours. At 100% new
dispatches are blocked (`AEGISDeptBudgetExceeded` → `aegis.budget.exceeded`
from F6 §F6.8).

## First 3 things to check

1. **`aegis_fairshare_wait_time_p99` per dept** — is the over-budget
   dept also high-wait? That's a runaway loop; a single user / agent
   inside the dept is exhausting it.
2. **Approval traffic** — `aegis_approval_requests_per_task_p95`
   filter to this dept. High approval requests = human-bottlenecked
   agent = retry loops = burn.
3. **Recent budget cap changes** — `git log --since="2 weeks ago" --
   internal/capability/`. A lowered cap can cause earlier saturation.

## How to mitigate

1. If a single user is the cause: `aegis-cli principal suspend
   <principal_id>` (F5b / Kill Switch, S12).
2. If dept-wide growth: ask finance for a budget raise via the normal
   procurement flow; do NOT silently raise the cap.

## How to page

Page **finance** (`#aegis-finance`) for budget decisions; loop in
**platform** if dispatch is being blocked. This is a finance + ops
joint review; SLA impact is at 100% (not 90%).
