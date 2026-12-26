<!-- gitnexus:start -->
# GitNexus — Code Intelligence

This project is indexed by GitNexus as **AEGIS** (12001 symbols, 39035 relationships, 300 execution flows). Use the GitNexus MCP tools to understand code, assess impact, and navigate safely.

> If any GitNexus tool warns the index is stale, run `npx gitnexus analyze` in terminal first.

## Always Do

- **MUST run impact analysis before editing any symbol.** Before modifying a function, class, or method, run `gitnexus_impact({target: "symbolName", direction: "upstream"})` and report the blast radius (direct callers, affected processes, risk level) to the user.
- **MUST run `gitnexus_detect_changes()` before committing** to verify your changes only affect expected symbols and execution flows.
- **MUST warn the user** if impact analysis returns HIGH or CRITICAL risk before proceeding with edits.
- When exploring unfamiliar code, use `gitnexus_query({query: "concept"})` to find execution flows instead of grepping. It returns process-grouped results ranked by relevance.
- When you need full context on a specific symbol — callers, callees, which execution flows it participates in — use `gitnexus_context({name: "symbolName"})`.

## When Debugging

1. `gitnexus_query({query: "<error or symptom>"})` — find execution flows related to the issue
2. `gitnexus_context({name: "<suspect function>"})` — see all callers, callees, and process participation
3. `READ gitnexus://repo/AEGIS/process/{processName}` — trace the full execution flow step by step
4. For regressions: `gitnexus_detect_changes({scope: "compare", base_ref: "main"})` — see what your branch changed

## When Refactoring

- **Renaming**: MUST use `gitnexus_rename({symbol_name: "old", new_name: "new", dry_run: true})` first. Review the preview — graph edits are safe, text_search edits need manual review. Then run with `dry_run: false`.
- **Extracting/Splitting**: MUST run `gitnexus_context({name: "target"})` to see all incoming/outgoing refs, then `gitnexus_impact({target: "target", direction: "upstream"})` to find all external callers before moving code.
- After any refactor: run `gitnexus_detect_changes({scope: "all"})` to verify only expected files changed.

## Never Do

- NEVER edit a function, class, or method without first running `gitnexus_impact` on it.
- NEVER ignore HIGH or CRITICAL risk warnings from impact analysis.
- NEVER rename symbols with find-and-replace — use `gitnexus_rename` which understands the call graph.
- NEVER commit changes without running `gitnexus_detect_changes()` to check affected scope.

## Tools Quick Reference

| Tool | When to use | Command |
|------|-------------|---------|
| `query` | Find code by concept | `gitnexus_query({query: "auth validation"})` |
| `context` | 360-degree view of one symbol | `gitnexus_context({name: "validateUser"})` |
| `impact` | Blast radius before editing | `gitnexus_impact({target: "X", direction: "upstream"})` |
| `detect_changes` | Pre-commit scope check | `gitnexus_detect_changes({scope: "staged"})` |
| `rename` | Safe multi-file rename | `gitnexus_rename({symbol_name: "old", new_name: "new", dry_run: true})` |
| `cypher` | Custom graph queries | `gitnexus_cypher({query: "MATCH ..."})` |

## Impact Risk Levels

| Depth | Meaning | Action |
|-------|---------|--------|
| d=1 | WILL BREAK — direct callers/importers | MUST update these |
| d=2 | LIKELY AFFECTED — indirect deps | Should test |
| d=3 | MAY NEED TESTING — transitive | Test if critical path |

## Resources

| Resource | Use for |
|----------|---------|
| `gitnexus://repo/AEGIS/context` | Codebase overview, check index freshness |
| `gitnexus://repo/AEGIS/clusters` | All functional areas |
| `gitnexus://repo/AEGIS/processes` | All execution flows |
| `gitnexus://repo/AEGIS/process/{name}` | Step-by-step execution trace |

## Self-Check Before Finishing

Before completing any code modification task, verify:
1. `gitnexus_impact` was run for all modified symbols
2. No HIGH/CRITICAL risk warnings were ignored
3. `gitnexus_detect_changes()` confirms changes match expected scope
4. All d=1 (WILL BREAK) dependents were updated

## Keeping the Index Fresh

After committing code changes, the GitNexus index becomes stale. Re-run analyze to update it:

```bash
npx gitnexus analyze
```

If the index previously included embeddings, preserve them by adding `--embeddings`:

```bash
npx gitnexus analyze --embeddings
```

To check whether embeddings exist, inspect `.gitnexus/meta.json` — the `stats.embeddings` field shows the count (0 means no embeddings). **Running analyze without `--embeddings` will delete any previously generated embeddings.**

> Claude Code users: A PostToolUse hook handles this automatically after `git commit` and `git merge`.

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
3. **Never edit shipped migrations (R7):** Migrations `0005`–`0028` are shipped and checksum-verified in Postgres. Any DDL for new spec deltas MUST go into a new up-only migration (check `origin/main` and open branches first; never duplicate a 4-digit prefix).
4. **Close the loop after coding:** After implementing and verifying a delta/phase (`go test ./...`, `make lint`), update `Impl-Rev` in the spec header, remove completed items from its `Pending Deltas` line, and mark the row `✅` in `docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md` (§1 & §1.5).

## Cloud ↔ Local Coordination Protocol (Claude Cloud + Antigravity Local)

When Claude (Cloud) and Antigravity (Local) both modify this repository:

1. **PR-only `main`:** Never push directly to `main` from either side. Create one short-lived branch per task:
   - Cloud: `claude/<topic>` (delete after merge; do not reuse a merged branch).
   - Local: `local/<topic>` or `fix/<topic>` (use a sibling git worktree like `C:\AEGIS__<topic>` when keeping local daemons running on `C:\AEGIS`).
   - Rebase onto `origin/main` before merging; wait for `.github/workflows/ci.yml` (`fast-checks`, `graph-gate`, `migrations`) to pass.
2. **Ownership lanes to avoid conflicts:**
   - Cloud favors: `internal/factory/*`, `cmd/gatewayd/wire_*.go`, `tests/e2e/`, backend CI/PRD updates.
   - Local favors: `node-daemon/*`, `admin-console/*` (live browser checks), `internal/cluster/*`, Windows/WSL2/Docker runtime fixes, local Postgres migrations, GitNexus indexing.
   - Follow the `cmd/gatewayd/wire_*.go` pattern: put new wiring in a dedicated file so `cmd/gatewayd/main.go` only changes by 1–3 lines.
3. **Migrations (`db/migrations/`):** Before creating a SQL file, run `git fetch origin` and check `origin/main` plus any open `origin/claude/*` branch for the highest 4-digit prefix. Do not reuse prefixes (only legacy `0015` is exempt in CI).
4. **Keep PR diffs clean:** Never commit `.claude/`, `data/`, or `.env`. Do not commit auto-generated GitNexus symbol-count churn in `AGENTS.md` / `CLAUDE.md` (`git restore AGENTS.md CLAUDE.md` if only that single stats line changed).
5. **Post-merge local sync:** After merging a Cloud PR into `main`, run `powershell -File scripts/sync-main.ps1` (add `-ApplyMigrations` and/or `-Analyze` as needed) to pull `--ff-only`, verify migration prefixes, detect rebuilds (`admin-console/`, `cmd/`/`internal/`, `node-daemon/`), and refresh GitNexus.

