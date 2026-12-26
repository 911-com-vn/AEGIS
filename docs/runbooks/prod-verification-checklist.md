# AEGIS Production Verification Checklist

Run these checks before promoting `main` to production:

## 1. Environment & Secrets
- Run `powershell -File scripts/verify-prod-env.ps1` (Windows) or `bash scripts/verify-prod-env.sh` (Linux).
- Confirm `AEGIS_NATS_URL` uses `tls://user:pass@host:4222`.
- Confirm `AEGIS_DEV_AUTH` and `AEGIS_DEV_ALLOW_PLAINTEXT_TAP` are **unset**.
- Confirm `AEGIS_CONFIG_WRITE_ENABLED` is unset in immutable container deployments.

## 2. Database Hardening
- Verify all migrations through `0042+` are applied with matching SHA256 checksums in `schema_migrations`.
- Apply [audit_ledger_role.sql](./audit_ledger_role.sql) so the runtime gateway uses a non-owner role that cannot `UPDATE`, `DELETE`, or `TRUNCATE` `audit_ledger`.

## 3. HA & Object Storage
- Verify Redis (`AEGIS_REDIS_ADDR`) backs automation occurrence locks, Asynq dispatch queue, and F20.1 preview ticket `jti` single-use/revocation store.
- Verify `AEGIS_ARTIFACT_S3_BUCKET` upload/download/purge round-trip across two gateway replicas.

## 4. Transport, Isolation & Real E2E
- Verify node mTLS + CRL revocation (`AEGIS_TLS_CLIENT_CRL_FILE` and `POST /api/v1/nodes/revocations`).
- Run `gVisor` (`runsc`) / Kata microVM smoke test (`isolation:gvisor` / `isolation:microvm` node labels).
- Run F18 benchmark suite against a real LLM judge provider (`practice_clone` enabled on non-primary template DB).
- Confirm run-bound MCP tokens work end-to-end with `AEGIS_MCP_URL` set.
- Re-verify the 15 High security findings from F18–F20 on the release tag.
