<!-- gitnexus:start -->
# GitNexus — Code Intelligence

This project is indexed by GitNexus as **AEGIS** (3501 symbols, 8228 relationships, 111 execution flows). Use the GitNexus MCP tools to understand code, assess impact, and navigate safely.

> Index stale? Run `node .gitnexus/run.cjs analyze` from the project root — it auto-selects an available runner. No `.gitnexus/run.cjs` yet? `npx gitnexus analyze` (npm 11 crash → `npm i -g gitnexus`; #1939).

## Always Do

- **MUST run impact analysis before editing any symbol.** Before modifying a function, class, or method, run `impact({target: "symbolName", direction: "upstream"})` and report the blast radius (direct callers, affected processes, risk level) to the user.
- **MUST run `detect_changes()` before committing** to verify your changes only affect expected symbols and execution flows. For regression review, compare against the default branch: `detect_changes({scope: "compare", base_ref: "main"})`.
- **MUST warn the user** if impact analysis returns HIGH or CRITICAL risk before proceeding with edits.
- When exploring unfamiliar code, use `query({search_query: "concept"})` to find execution flows instead of grepping. It returns process-grouped results ranked by relevance.
- When you need full context on a specific symbol — callers, callees, which execution flows it participates in — use `context({name: "symbolName"})`.
- For security review, `explain({target: "fileOrSymbol"})` lists taint findings (source→sink flows; needs `analyze --pdg`).

## Never Do

- NEVER edit a function, class, or method without first running `impact` on it.
- NEVER ignore HIGH or CRITICAL risk warnings from impact analysis.
- NEVER rename symbols with find-and-replace — use `rename` which understands the call graph.
- NEVER commit changes without running `detect_changes()` to check affected scope.

## Resources

| Resource | Use for |
|----------|---------|
| `gitnexus://repo/AEGIS/context` | Codebase overview, check index freshness |
| `gitnexus://repo/AEGIS/clusters` | All functional areas |
| `gitnexus://repo/AEGIS/processes` | All execution flows |
| `gitnexus://repo/AEGIS/process/{name}` | Step-by-step execution trace |

## CLI

| Task | Read this skill file |
|------|---------------------|
| Understand architecture / "How does X work?" | `.claude/skills/gitnexus/gitnexus-exploring/SKILL.md` |
| Blast radius / "What breaks if I change X?" | `.claude/skills/gitnexus/gitnexus-impact-analysis/SKILL.md` |
| Trace bugs / "Why is X failing?" | `.claude/skills/gitnexus/gitnexus-debugging/SKILL.md` |
| Rename / extract / split / refactor | `.claude/skills/gitnexus/gitnexus-refactoring/SKILL.md` |
| Tools, resources, schema reference | `.claude/skills/gitnexus/gitnexus-guide/SKILL.md` |
| Index, status, clean, wiki CLI commands | `.claude/skills/gitnexus/gitnexus-cli/SKILL.md` |

<!-- gitnexus:end -->

## Spec-Driven Implementation Protocol (F15–F21)

When implementing or reviewing Software Factory phases (F15–F21):

1. **Always check the Spec Delta Queue first:** Read `docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md` (**§1** and **§1.5 Spec Delta Queue**) before assuming a phase is complete.
2. **Compare `Spec-Rev` vs `Impl-Rev`:** Every updated spec declares `Spec-Rev` and `Impl-Rev` plus a `⚠️ Pending Deltas` block at the top of the file. Whenever `Spec-Rev > Impl-Rev`, implement all listed pending delta IDs (`F17-Δ*`, `F19-Δ*`, `F20-Δ*`, etc.) and their tests.
3. **Never edit shipped migrations (R7):** Migrations `0005`–`0021` are shipped and checksum-verified in Postgres. Any DDL for post-v1 spec deltas MUST go into a new up-only migration (`0022_f17_f20_zite_deltas.sql` for F17–F20 deltas, `0023_workspace_apps_workflows.sql` for F21).
4. **Close the loop after coding:** After implementing and verifying a delta/phase (`go test ./...`, `make lint`), update `Impl-Rev` in the spec header, remove completed items from its `Pending Deltas` line, and mark the row `✅` in `docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md` (§1 & §1.5).
