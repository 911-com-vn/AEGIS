# AEGISAuditLedgerNotWriting

## What it means

The gateway has been asked to write audit events for more than 5 minutes and
none was written. An idle gateway does not raise this alert. The audit ledger
(spec §22.1 #17; F3 `internal/audit/ledger.go`) is append-only and
its integrity is the basis for trust in every other SLO. A gap means
one of these:

- The gateway is failing to write (Postgres connection dead).
- The audit sink (ledger) itself is failing.

## First 3 things to check

1. **Postgres status** — `psql -c 'SELECT 1'` against the audit
   database. If connection refused: that's your cause.
2. **`aegis_audit_sink` config** — `cmd/gatewayd/main.go` sets
   `AuditLedger`; verify it wasn't swapped to `audit.NoopLedger{}`.
3. **Recent migrations** — the schema may have shifted, leaving the
   `event_seq` lock stuck. Check `migrations/` and `audit_ledger.next_seq`.

## How to mitigate

1. If Postgres down: follow standard db-outage runbook
   (`runbooks/db_outage.md`); audit writes recover with the gateway.
2. If sink config wrong: revert deploy; audit resumes immediately.
3. If you suspect tampering or buffer exhaustion: SHIP THE PAGE — this
   is a P0. The audit ledger gap is the worst possible signal because
   every other SLO depends on it.

## How to page

Page **security** (`#aegis-security`) immediately. This is a P0
regardless of business hours. If `AEGISLaneSLOViolated` fires at the
same time, the cause is likely the gateway itself — page platform
in parallel.
