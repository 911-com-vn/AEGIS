# AEGISPromptCacheRegression

## What it means

`aegis_prompt_cache.hit_rate` (spec §22.1 metric #6) dropped by more
than 20% from its rolling-hour baseline and held for 15 minutes.
This is the cost-regression sentinel — sustained miss means we're
spending more per task (Claude runs only; other engines do not report it); eventually capped by budget exhaustion
(AEGISDeptBudgetExceeded fires next).

## First 3 things to check

1. **Interceptor mix** — `node-daemon/interceptors/select.mjs` strategy
   distribution: a spike in proxy vs hook affects cache eligibility.
2. **`aegis_lane_slow_request_rate`** companion — high slow-lane
   rejections correlate with cache break (long contexts don't cache).
3. **Recent deploys** — `git log --since="2 hours ago" -- node-daemon/`.
   A new system-prompt injection point (F7 §14.1) breaks cache.

## How to mitigate

1. Roll back the most recent system-prompt-touching deploy if one
   shipped in the regression window.
2. Audit F7 `append_context.mjs` calls — every call should still
   append at end of last user message, NOT system prompt.
3. If sustained > 30m: drop to a milder `AEGIS_CACHE_FALLBACK`
   (reroute through proxy hook instead of proxy HTTP) — costs latency,
   restores hit rate.

## How to page

Page **platform** (`#aegis-platform`). This is a cost alert, not a
user-impact alert, so page on a 24h SLA, not immediately — unless
coupled with `AEGISDeptBudgetExceeded`.
