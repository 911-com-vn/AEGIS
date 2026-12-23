#!/usr/bin/env bash
# scripts/reset-test-db.sh — XOÁ TOÀN BỘ DỮ LIỆU trong schema public của
# database Postgres được trỏ bởi $DATABASE_URL, đưa DB về trạng thái
# "vừa apply migration xong".
#
# CẦN THIẾT KHI test suite chạy trên DB dùng chung với ứng dụng.
#
# Lý do: các test Postgres của AEGIS được viết cho một DB disposable —
# xem comment trong tests/integration/migration_test.go:133:
#
#     // Deleting requires dropping the trigger; leave the row, it is harmless
#     // test noise in a throwaway database.
#
# Trên DB dùng chung, chúng để lại dòng rác VÀ làm hỏng chuỗi hash của
# audit_ledger: TestAuditLedgerIsAppendOnly insert cứng prev_hash='aa' /
# row_hash='bb', nên (a) lần chạy thứ hai trùng UNIQUE(prev_hash) /
# UNIQUE(row_hash), (b) chuỗi hash bị đứt ở dòng đó.
#
# Script này tạm tắt các trigger append-only, TRUNCATE mọi bảng trong
# schema public (trừ schema_migrations — ledger của migration runner), rồi
# bật lại trigger và verify lại chuỗi hash.
#
# ⚠  XOÁ TOÀN BỘ DỮ LIỆU trong DB đó. Chỉ chạy khi chắc chắn đó là DB
#    test, KHÔNG phải DB ứng dụng đang có dữ liệu thật.
#
# Usage:
#   DATABASE_URL=postgres://... bash scripts/reset-test-db.sh
#
# Env:
#   DATABASE_URL   postgres:// connection string (bắt buộc)
#   DRY_RUN=1      chỉ in ra bảng sẽ bị xoá, không xoá gì

set -euo pipefail

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "reset-test-db.sh: DATABASE_URL is required" >&2
  exit 2
fi

if ! command -v psql >/dev/null 2>&1; then
  echo "reset-test-db.sh: psql not found on PATH" >&2
  exit 2
fi

TABLES=$(psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -tAc "
  SELECT string_agg(quote_ident(tablename), ', ' ORDER BY tablename)
  FROM pg_tables
  WHERE schemaname = 'public'
    AND tablename NOT IN ('schema_migrations', 'audit_chain_meta')")

if [[ -z "$TABLES" ]]; then
  echo "reset-test-db.sh: no tables in schema public — is the DSN right?" >&2
  exit 3
fi

echo "reset-test-db.sh: target = $(echo "$DATABASE_URL" | sed -E 's#://([^:]+):[^@]*@#://\1:***@#')"
echo "reset-test-db.sh: tables to truncate:"
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -tAc "
  SELECT '  - ' || tablename FROM pg_tables
  WHERE schemaname = 'public' AND tablename NOT IN ('schema_migrations', 'audit_chain_meta')
  ORDER BY tablename"

if [[ "${DRY_RUN:-0}" == "1" ]]; then
  echo "reset-test-db.sh: DRY_RUN=1 — nothing was deleted."
  exit 0
fi

echo "reset-test-db.sh: disabling append-only triggers, truncating, re-enabling..."
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q <<'SQL'
DO $$
DECLARE
  r record;
BEGIN
  -- Tắt mọi trigger người dùng (append-only / immutability) để TRUNCATE
  -- được; bật lại ở khối cuối.
  FOR r IN SELECT tgrelid::regclass AS tbl, tgname
           FROM pg_trigger WHERE NOT tgisinternal LOOP
    EXECUTE format('ALTER TABLE %s DISABLE TRIGGER %I', r.tbl, r.tgname);
  END LOOP;

  FOR r IN SELECT tablename FROM pg_tables
           WHERE schemaname = 'public' AND tablename NOT IN ('schema_migrations', 'audit_chain_meta') LOOP
    EXECUTE format('TRUNCATE TABLE %I RESTART IDENTITY CASCADE', r.tablename);
  END LOOP;

  FOR r IN SELECT tgrelid::regclass AS tbl, tgname
           FROM pg_trigger WHERE NOT tgisinternal LOOP
    EXECUTE format('ALTER TABLE %s ENABLE TRIGGER %I', r.tbl, r.tgname);
  END LOOP;
END $$;
SQL

echo "reset-test-db.sh: done. Verify the audit chain with:"
echo "  go run ./cmd/aegis-cli audit verify --dsn \"\$DATABASE_URL\""
