# Baseline: Prompt Cache Hit Rate

**Why this matters:** Spec §14.1 mandates injecting Step 0 context at the *end*
of the last user message to preserve prompt cache. A regression here silently
inflates token cost 5–10×. This baseline gives us the number to compare
against after F7 introduces proxy/hook interceptors.

**When measured:** F7 (Proxy/Hook Interceptor).

**Target:** No regression vs this baseline within ±5% statistical noise.
Hard alert on >20% drop (§1.4 of spec).

## Current measurement

F7 slice (2026-09-07): live probe only — **N=1, not the F7.2 100-task campaign**.
Numeric no-regression gate stays F8+.

| Engine | Cache hit rate | Sample size | Date |
|---|---|---|---|
| claude (OAuth / HookInterceptor) | not measured (probe N=1) | 1 | 2026-09-07 |

## Measurement procedure (for F7)

1. Run 100 Profile B tasks against each enabled engine (claude-code, codex, deepseek).
2. Count `cache_read_input_tokens / total_input_tokens` per task.
3. Aggregate; report p50 + p95.
4. Re-run after enabling Proxy/Hook interceptor.
5. Alert if drop > 20%.
6. Update this document with new numbers + date.
