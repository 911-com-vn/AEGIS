# Runbook: AEGISAutomationAutoPaused

## Symptom
`aegis_automation_auto_paused_total` incremented because an automation hit consecutive failure or provider quota thresholds (`AEGIS_AUTO_MAX_CONSECUTIVE_FAILURES` / `AEGIS_AUTO_MAX_CONSECUTIVE_QUOTA`).

## Remediation
1. Open `/admin/automations` or query `GET /api/v1/system/anomalies` to see `auto_paused_reason` and `consecutive_failures`.
2. Resolve the underlying issue (e.g., expired credentials, provider quota, invalid prompt/interval).
3. Re-enable the automation via `PATCH /api/v1/automations/:id/enabled` (`{"enabled": true}`), which automatically resets `consecutive_failures` and clears `auto_paused_reason`.
