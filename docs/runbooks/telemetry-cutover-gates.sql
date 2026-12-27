-- docs/runbooks/telemetry-cutover-gates.sql
-- F17-Δ20 #299: Reference SQL cutover gate queries adapted from Orca
-- docs/agents-md-refs/protected-telemetry-milestones/queries/cutover-gate.sql.

-- 24h activation check (read-only template):
SELECT
    COUNT(*) FILTER (WHERE status = 'COMPLETED') AS completed_runs,
    COUNT(*) FILTER (WHERE status IN ('FAILED', 'ORPHANED')) AS failed_runs,
    COUNT(*) AS total_runs
FROM run_state
WHERE created_at >= NOW() - INTERVAL '24 hours';
