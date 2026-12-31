# Runbook: AEGISEngineQuotaStorm

## Symptom
`aegis_engine_quota_errors_total{engine}` increased by >= 3 within 10 minutes and the fleet Quota Circuit Breaker opened.

## Impact
New dispatches targeting the affected engine are temporarily held (`ErrEngineQuotaCooldown`) to stop container/token spam while the provider resets quota.

## Remediation
1. Check `GET /api/v1/system/anomalies` or the Admin Console health banner for the affected engine and `open_until` / `resets_at`.
2. Inspect `/admin/automations` for any high-frequency or misconfigured automation that exhausted the token plan.
3. Wait for the provider quota window to reset (half-open probe auto-recovers), or switch workloads to a secondary engine/account.
