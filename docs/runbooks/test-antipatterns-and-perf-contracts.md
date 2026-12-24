# Test Anti-Patterns & Perf-Contract Ceilings

> **F17-Δ18 #293** — Adapted from Orca `docs/agents-md-refs/test-antipatterns.md`.

## Rules
- Test only real behavior owned by the module (security, wire formats, data integrity, concurrency invariants).
- Hardcode expected values; never recompute expected output with production helpers.
- Avoid wall-clock timing assertions in unit tests; use deterministic inputs or fake clocks.
- Avoid asserting CSS class strings or third-party library internals.
- Keep one test per distinct contract instead of Cartesian `it.each` matrices.

## Perf Contracts (I/O Ceiling Pattern)
When guarding against N+1 SQL queries or RPC fan-out regressions:
- Count logical operations (queries, RPC frames, fs reads) rather than milliseconds.
- Assert exact literal ceilings at `N` and `10N` so accidental regressions fail CI immediately.
