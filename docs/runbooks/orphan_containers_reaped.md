# Runbook: AEGISOrphanContainersReaped

## Symptom
`aegis_orphan_containers_reaped_total{node_id}` increased by >= 3 within 30 minutes.

## Cause
The node daemon's label-gated container reaper (`aegis.managed=true`, `aegis.node_id=<node>`) had to force-remove orphaned, dead, or TTL-expired containers.

## Remediation
1. Check `journalctl -u aegis-node-*` (Linux) or `data/<node>.err.log` (Windows) for crash/restart loops or Docker daemon errors.
2. Check node RAM/Disk health on `/admin/nodes`.
3. If legitimate long-running tasks are hitting TTL, raise `AEGIS_CONTAINER_MAX_TTL_MS` on the worker node.
