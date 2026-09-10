#!/usr/bin/env bash
# db/migrations/run.sh — apply the AEGIS SQL migrations, in order, exactly once.
#
# Why this exists: the repo previously had NO runner. Two directories
# (./migrations and ./db/migrations) both held a CREATE TABLE for
# knowledge_records with incompatible columns, two files shared the version
# 0008, a file named migrations/run.sh was referenced by three documents but
# never written, and there was no schema_migrations table anywhere — so no
# database could say which migrations it had. A fresh database then applied
# ./migrations/0004 first (lower version), won the CREATE TABLE IF NOT EXISTS,
# and every knowledge query failed with 'column "body" does not exist'.
#
# Contract
#   * ORDER           lexical by filename within db/migrations/ ; retired/ and
#                     any non-matching file are ignored.
#   * IDENTITY        the FILENAME. Version numbers are cosmetic ordering keys;
#                     renaming or renumbering a file is therefore detectable
#                     rather than silently re-applied.
#   * INTEGRITY       each applied file's sha256 is recorded. Editing an
#                     already-applied migration fails the run loudly instead of
#                     leaving environments quietly divergent.
#   * ATOMICITY       every file is applied inside one transaction with
#                     ON_ERROR_STOP, so a failing migration leaves no half state.
#   * ADOPTION        --baseline records every current file as applied WITHOUT
#                     running it. That is how a pre-existing database (created
#                     before this runner existed) joins the ledger.
#
# Usage
#   DATABASE_URL=postgres://user:pass@host:5432/db db/migrations/run.sh [mode]
#
# Modes
#   (default)   apply every unapplied migration, in order
#   --baseline  stamp all current files as applied without executing them
#   --status    print the ledger next to the files on disk (no writes)
#   --dry-run   print what would be applied, run nothing
#   --check     verify checksums only; exit non-zero on drift (for CI)
#
# Env
#   DATABASE_URL   postgres:// connection string (required)
#   MIGRATIONS_DIR override the directory (default: this script's directory)

set -euo pipefail

MIGRATIONS_DIR="${MIGRATIONS_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)}"
MODE="${1:-apply}"

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "run.sh: DATABASE_URL is required (postgres://user:pass@host:port/db)" >&2
  exit 2
fi

if ! command -v psql >/dev/null 2>&1; then
  echo "run.sh: psql not found on PATH" >&2
  exit 2
fi

# macOS ships shasum; most Linux images ship sha256sum.
if command -v sha256sum >/dev/null 2>&1; then
  hash_file() { sha256sum "$1" | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
  hash_file() { shasum -a 256 "$1" | awk '{print $1}'; }
else
  echo "run.sh: need sha256sum or shasum" >&2
  exit 2
fi

# SQL quoted for a single-quoted literal.
sql_quote() { printf "%s" "$1" | sed "s/'/''/g"; }

psql_q() { psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -tAc "$1"; }

ensure_ledger() {
  # DO block, not CREATE TABLE IF NOT EXISTS: the latter emits a NOTICE on every
  # run once the table exists, which is pure noise in CI logs.
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q -c "
    DO \$\$ BEGIN
      IF NOT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'schema_migrations') THEN
        CREATE TABLE schema_migrations (
          version    TEXT        NOT NULL,
          filename   TEXT        PRIMARY KEY,
          checksum   TEXT        NOT NULL,
          applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
        );
      END IF;
    END \$\$;" >/dev/null
}

# Ordered list of migrations: NNNN_*.sql directly in MIGRATIONS_DIR.
# retired/ and anything without the NNNN_ prefix are deliberately excluded.
list_migrations() {
  find "$MIGRATIONS_DIR" -maxdepth 1 -type f -name '[0-9][0-9][0-9][0-9]_*.sql' | sort
}

version_of() { basename "$1" | cut -d_ -f1; }

applied_checksum() {
  psql_q "SELECT checksum FROM schema_migrations WHERE filename = '$(sql_quote "$(basename "$1")")'"
}

applied_count() {
  psql_q "SELECT count(*) FROM schema_migrations"
}

record() { # record <file>
  local f="$1" name ver sum
  name="$(basename "$f")"
  ver="$(version_of "$f")"
  sum="$(hash_file "$f")"
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q -c "
    INSERT INTO schema_migrations (version, filename, checksum)
    VALUES ('$(sql_quote "$ver")', '$(sql_quote "$name")', '$(sql_quote "$sum")')
    ON CONFLICT (filename) DO UPDATE SET checksum = EXCLUDED.checksum, version = EXCLUDED.version;" >/dev/null
}

case "$MODE" in
  --status)
    ensure_ledger
    printf '%-42s %-24s %s\n' "FILE" "LEDGER" "CHECKSUM"
    while IFS= read -r f; do
      name="$(basename "$f")"
      stored="$(applied_checksum "$f")"
      sum="$(hash_file "$f")"
      if [[ -z "$stored" ]]; then
        state="(not applied)"
      elif [[ "$stored" == "$sum" ]]; then
        state="applied"
      else
        state="DRIFTED"
      fi
      printf '%-42s %-24s %s\n' "$name" "$state" "${sum:0:12}"
    done < <(list_migrations)
    echo
    echo "ledger rows: $(applied_count)"
    exit 0
    ;;
  --check)
    ensure_ledger
    drift=0
    while IFS= read -r f; do
      stored="$(applied_checksum "$f")"
      [[ -z "$stored" ]] && continue
      sum="$(hash_file "$f")"
      if [[ "$stored" != "$sum" ]]; then
        echo "DRIFT: $(basename "$f") was applied as $stored but is now $sum" >&2
        drift=1
      fi
    done < <(list_migrations)
    if [[ $drift -ne 0 ]]; then
      echo "run.sh --check: an already-applied migration was edited. Never edit an" >&2
      echo "applied migration: add a new one. Environments that ran the old bytes" >&2
      echo "cannot be reconciled automatically." >&2
      exit 1
    fi
    echo "run.sh --check: no drift across $(applied_count) applied migration(s)"
    exit 0
    ;;
esac

ensure_ledger

if [[ "$MODE" == "--baseline" ]]; then
  n=0
  while IFS= read -r f; do
    if [[ -z "$(applied_checksum "$f")" ]]; then
      record "$f"
      echo "baseline  $(basename "$f")"
      n=$((n + 1))
    fi
  done < <(list_migrations)
  echo "run.sh: baselined $n migration(s); nothing was executed"
  exit 0
fi

pending=0
applied=0
while IFS= read -r f; do
  name="$(basename "$f")"
  stored="$(applied_checksum "$f")"
  sum="$(hash_file "$f")"

  if [[ -n "$stored" ]]; then
    if [[ "$stored" != "$sum" ]]; then
      echo "run.sh: REFUSING — $name is already applied with a different checksum." >&2
      echo "  recorded: $stored" >&2
      echo "  on disk : $sum" >&2
      exit 1
    fi
    applied=$((applied + 1))
    continue
  fi

  pending=$((pending + 1))
  if [[ "$MODE" == "--dry-run" ]]; then
    echo "would apply  $name"
    continue
  fi

  echo "applying     $name"
  # One transaction per file: a failure leaves the database untouched by it.
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q --single-transaction -f "$f"
  record "$f"
done < <(list_migrations)

if [[ "$MODE" == "--dry-run" ]]; then
  echo "run.sh: $pending pending, $applied already applied (dry run, nothing executed)"
else
  echo "run.sh: $pending applied, $applied already up to date"
fi
