# Runbook: Factory Definition as Code (F15)

> **Status:** Draft runbook for F15 (scope v1 approved 2026-12-22). Source of truth: `docs/superpowers/specs/2026-12-21-aegis-f15-factory-definition-design.md` (§8, §10, §11, §13) and `docs/architecture/load-bearing-rules.md` (R16-R18).

## Purpose

Operate Factory definitions safely: validate, apply, rollback, and sync a version-controlled `factory.yaml` + resource tree (Open Factory Spec v0.2.0). A definition snapshot (`fdef_...`) is immutable; work items pin the snapshot they were created with.

## Safety invariants

- **R16:** `factory_definitions` is immutable. Every definition is validated by the same validator before apply; active pointer changes only inside a tx after successful validation.
- **R17:** Apply/rollback/sync accept only a **human principal**. Agent tokens must be rejected (403).
- **R18:** Snapshot `sha256` is the canonical hash of `files`; apply of the same sha is a no-op (no new snapshot row).
- **R1/R13:** All routes require bearer auth (except `/healthz`); MCP tools go through PolicyGate.
- **Secrets:** definition files store secret **names** only. Never put secret values in definition files, API payloads, DB, or logs. Git token is server-side env `AEGIS_FACTORY_GITHUB_TOKEN` (not in definition/DB).

How to write the `blueprint` of `factory.yaml` is explained, in Vietnamese, in [factory-blueprints.md](factory-blueprints.md).

## CLI (offline, no DB/gateway)

Command (T11): `aegis factory validate <path> [--json] [--github-annotations] [--quiet] [--max-errors N]`

- Uses `internal/factory/definition.Validate(os.DirFS(path), ...)` (same engine as API/MCP/PR check).
- `schemaVersion` in the file decides validation; wrong version => `E0302_SCHEMA_VERSION`.
- Output text: `path:line:col: severity CODE: message`. `--json` emits `ValidationReport`.

| Exit code | Meaning | Action |
|---:|---|---|
| 0 | Valid (warnings allowed) | Safe to proceed to apply/sync flow. |
| 1 | Validation errors present | Fix diagnostics (`path:line:col`, code), re-run. |
| 2 | Usage/IO error (path unreadable, bad args) | Fix command/path/permissions. |

Examples:

```sh
# local validate
aegis factory validate ./my-factory --json

# PR annotation format (GitHub Actions)
aegis factory validate ./my-factory --github-annotations
```

## REST API (all under `/api/v1`, bearer required)

Common: workspace access is required; missing access returns **404 `factory_not_found`** (do not leak existence). Mutation routes (`POST /factories`, apply, sync) require `KindHuman`; agent bearer => **403 `agent_cannot_apply`**. `validate` is read-only (no DB write; request audit middleware may still record request).

| Operation | Method & path | Request (summary) | Success |
|---|---|---|---|
| List | `GET /api/v1/factories?workspace_id=&limit=&cursor=` | workspace-scoped | 200 `{items:[FactorySummary], next_cursor?}` |
| Create | `POST /api/v1/factories` | `{workspace_id,name,alias,source,git?,definition?}` | 201 `{factory}`; if `definition` included: validate+apply atomic (invalid => 422, factory not created) |
| Get | `GET /api/v1/factories/{id}` | - | 200 `{factory, active, last_sync...}` |
| List definitions | `GET /api/v1/factories/{id}/definitions?limit=&cursor=&include=files\|summary` | `definition_id=fdef_...` optional | 200 `{items:[SnapshotDTO], next_cursor?}` |
| Validate | `POST /api/v1/factories/{id}/definitions/validate` | `{source:"files",files:[...]}` or `{source:"git",commit?\|ref?}` | **200** `ValidationReport` (`ok` true/false), read-only, agent OK |
| Apply | `POST /api/v1/factories/{id}/definitions/apply` | managed files / git commit / rollback; optional `expected_active_id` | 201 applied; 200 `{applied:false}` when same sha as active (no-op) |
| Sync | `POST /api/v1/factories/{id}/definitions/sync` | `{ref?}` (default factory git_ref) | 200 changed/applied per sync_mode; invalid => 422, active unchanged |

### Apply flow (managed)

1. Confirm caller is human and has workspace access.
2. POST apply with `{source:"managed", files:[{path,content}], message?, expected_active_id?}`.
3. Server loads+validates (same engine L0-L4). Invalid => **422** with report, no DB write.
4. Same sha as active => **200** `{applied:false,...}` (no-op, no new row).
5. Tx: lock factory row, check `expected_active_id`, allocate `seq`, insert immutable `fdef_`, update active pointer, append audit `factory.definition.applied`. Conflict => 409.

### Rollback

- POST apply with `{source:"rollback", rollback_to:"fdef_...", message?}`.
- Creates a **new** snapshot (origin `rollback`, same files/sha, `parent_definition_id=<target>`, `seq+1`) and moves active pointer. Existing work items pinned to old snapshots are unaffected.

### Git sync

- Factory must be `source=git` (`github.com:owner/repo`, ref/path set). Managed => 409 `not_git_backed`.
- Server resolves ref/commit server-side (token `AEGIS_FACTORY_GITHUB_TOKEN`), verifies commit reachable from `git_ref`, fetches tree at commit, validates.
- `sync_mode=manual`: valid candidate is reported but **not** written as active (no candidate row per spec). `sync_mode=on_merge`: valid changed commit is applied.
- Invalid sync => 422 and active unchanged; upstream/git error => 502 and active unchanged; errors recorded (`last_sync_error`, audit `factory.definition.sync_failed`).

## Error matrix (§11)

| Situation | HTTP | Code | Operator action |
|---|---:|---|---|
| Missing/invalid bearer | 401 | (auth middleware) | Refresh token / fix auth. |
| Agent calls apply/sync | 403 | `agent_cannot_apply` | Use a human session. |
| No workspace access / other workspace | 404 | `factory_not_found` | Do not infer existence; check workspace. |
| Alias conflict / alias change | 409 | `factory_alias_exists` / `factory_alias_immutable` | Pick new alias / create new factory. |
| Bad JSON / missing field | 400 | `bad_request` | Fix request. |
| Payload too large (>1MiB/file, >8MiB/tree) | 413 | `definition_too_large` | Split/reduce files. |
| Definition invalid (validate/apply/sync) | 200 (validate) / 422 (apply,sync) | `definition_invalid` + `diagnostics[]` | Fix by `path:line:col`. |
| `expected_active_id` mismatch | 409 | `active_definition_changed` | Re-read definitions, retry with current active. |
| `source` mismatch | 422 | `source_mismatch` | Use factory's configured source. |
| Rollback target missing/other factory | 404 | `definition_not_found` | Pick valid `fdef_` in same factory. |
| Sync on managed factory | 409 | `not_git_backed` | Use managed apply. |
| Commit unreachable / git upstream error | 422 / 502 | `git_commit_unreachable` / `git_upstream_error` | Fix ref/commit; retry; active is unchanged. |
| Too many diagnostics | 200/422, `truncated:true` | (report truncated) | Raise `--max-errors` / fix first batch. |
| x-aegis bad key / workspace mismatch | 422 | `E0303` / `E0518` | Fix `x-aegis`. |

## Audit events (append-only, R3)

- `factory.created`
- `factory.definition.applied` (Outcome ok, `TaskID="fac:"+factoryID`, `Command="fdef_..."`)
- `factory.definition.rolled_back`
- `factory.definition.sync_failed`
- `factory.definition.sync_candidate` (manual sync valid but not applied)

Validate is read-only (no business event; request audit middleware may record request).

## Verification checklist (T13/doc handoff)

- [ ] `node tests/integration/load_bearing_rules_test.mjs` passes (R16-R18 present with existing enforcement artifacts).
- [ ] R16-R18 rows exist in `docs/architecture/load-bearing-rules.md` with Enforced by paths from spec §13.
- [ ] This runbook and `docs/runbooks/factory-pr-check.workflow.example.yml` exist.
- [ ] No files under `.github/workflows/` changed by this task.

## Open assumptions (scope v1 defaults, pending confirmation)

Q1-Q9 defaults from approved scope v1 apply until lead confirms: alias slug lowercase immutable; normalize `agents/` but reject `v1alpha1`; imports validate-shape + reject (`E0410`); GitHub-only git + `AEGIS_FACTORY_GITHUB_TOKEN` + workflow CLI PR check; `sync_mode` manual; scorer budget warning+default (`W0305`); `x-aegis.workspaceId` optional-but-must-match; MCP validate allows inline files. If any decision changes, update this runbook in the same PR as the code change.
