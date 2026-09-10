# db/migrations

The single source of truth for the AEGIS relational schema.

## Running

```bash
export DATABASE_URL='postgres://user:pass@host:5432/db'

db/migrations/run.sh              # apply everything pending, in order
db/migrations/run.sh --status     # ledger vs files on disk
db/migrations/run.sh --dry-run    # what would be applied
db/migrations/run.sh --check      # checksum drift only (CI)
db/migrations/run.sh --baseline   # adopt an existing DB without executing
```

`--baseline` records every current file as already applied **without running
it**. That is the adoption path for a database created before this runner
existed. It is the only mode that writes to the ledger without touching the
schema.

## Contract

| Property | Rule |
|---|---|
| **Order** | Lexical by filename, `[0-9][0-9][0-9][0-9]_*.sql`, directly in this directory. `retired/` and any file without the numeric prefix are ignored. |
| **Identity** | The **filename**. Version numbers are ordering keys, not identity — so renumbering a file is detected as an unapplied file rather than silently re-run. |
| **Integrity** | Each applied file's `sha256` is recorded in `schema_migrations`. Editing an already-applied file fails the run loudly; `--check` reports it. |
| **Atomicity** | Every file runs in one transaction with `ON_ERROR_STOP=1`. A failing migration leaves no half state (except DDL it cannot roll back — see below). |
| **Ledger** | `schema_migrations(version, filename PK, checksum, applied_at)`. |

> **Never edit an applied migration.** Add a new one. Environments that already
> ran the old bytes cannot be reconciled automatically, and the checksum guard
> will refuse rather than guess.

## Current set

| File | What it does |
|---|---|
| `0005_audit_ledger.sql` | audit_ledger table + append-only triggers + hash-chain columns |
| `0006_capabilities.sql` | capabilities table (mutable; see 0008) |
| `0007_approvals.sql` | approvals table (mutable; see 0008) |
| `0008_drop_immutable_triggers.sql` | drops the BEFORE UPDATE/DELETE triggers that made approvals and capabilities impossible to update. The immutable invariant is correct **only** for audit_ledger. |
| `0009_knowledge_records.sql` | pgvector knowledge schema — the definition `internal/knowledge/pg.go` reads |
| `0010_audit_chain_integrity.sql` | advisory-lock serialization, `UNIQUE(prev_hash)`/`UNIQUE(row_hash)` fork detection, `audit_chain_meta` sentinel |
| `0011_knowledge_lifecycle.sql` | recalled/endorsed counters + prune index |

Versions start at `0005`; `0001`–`0004` predate this directory and were never
committed here.

## retired/

`retired/` holds migrations that must never run again, with the reason in the
file header. It is excluded by the filename filter, not by a special case in
the runner.

- `0004_knowledge_records.sql` — the original F10 knowledge schema
  (`fact`/`source_type`). Superseded by `0009_knowledge_records.sql`, whose
  columns are incompatible. Because both were `CREATE TABLE IF NOT EXISTS` and
  `0004` sorted first, a runner scanning both directories created the wrong
  schema and every knowledge query then failed with
  `column "body" does not exist`.

## History — why this runner exists

Four defects were found by migrating a **clean** database rather than by
reading the files:

1. **Two migration directories.** `./migrations` and `./db/migrations` each
   defined `knowledge_records` with incompatible columns. `./migrations` is
   retired (see above).
2. **A phantom runner.** Three documents referenced `migrations/run.sh`; it was
   never written.
3. **`0010` could not run on a fresh database.** The sentinel `INSERT INTO
   audit_chain_meta` preceded the `CREATE TABLE audit_chain_meta` by 18 lines,
   and no other migration creates that table:
   `ERROR: relation "audit_chain_meta" does not exist`. The set therefore could
   **not bootstrap an empty database at all**.
4. **Duplicate version `0008`.** Two files shared it; the knowledge track was
   renumbered to `0009`–`0011` so versions are unique and dependency-correct.

Also corrected: `0011` redeclared `confidence` as `REAL DEFAULT 0.5` although
`0009` creates it as `DOUBLE PRECISION DEFAULT 1.0`. `ADD COLUMN IF NOT
EXISTS` skipped it silently, so the declaration never took effect and only
misled readers.

```bash
# Reproduce the bootstrap proof end to end:
createdb aegis_check
DATABASE_URL=postgres://postgres:aegis@localhost:5432/aegis_check db/migrations/run.sh
DATABASE_URL=postgres://postgres:aegis@localhost:5432/aegis_check db/migrations/run.sh  # 0 applied
```

## Adding a migration

1. `NNNN_short_description.sql`, next free number, one concern per file.
2. Prefer idempotent DDL (`IF NOT EXISTS`, guarded `DO $$` blocks) so a
   database that already converged stays converged.
3. Never edit a file that has been applied anywhere; add another.
4. `db/migrations/run.sh --dry-run` and the CI `migrations` job are the checks.

## Known limitation

`ADD CONSTRAINT ... UNIQUE (prev_hash)` in `0010` **fails** on a database whose
audit chain already contains a fork — the exact corruption it exists to detect:

```
ERROR:  could not create unique index "audit_ledger_prev_hash_unique"
DETAIL:  Key (prev_hash)=(\x00) is duplicated.
```

That is deliberate: repairing a fork means choosing which branch is canonical,
which is an operator decision, and silently rewriting history would defeat the
chain.
