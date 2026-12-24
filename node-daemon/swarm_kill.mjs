// node-daemon/swarm_kill.mjs — F17-Δ7 #29:
// Reconcile and kill orphaned child PIDs when a parent run terminates.

export function reconcileSwarmChildren({ trackedPids, aliveFn, killFn }) {
  const killed = [];
  const failed = [];
  for (const pid of trackedPids || []) {
    if (!Number.isInteger(pid) || pid <= 0) continue;
    let alive = false;
    try { alive = Boolean(aliveFn(pid)); } catch { alive = false; }
    if (!alive) continue;
    try {
      killFn(pid);
      killed.push(pid);
    } catch (err) {
      failed.push({ pid, error: err?.message ?? String(err) });
    }
  }
  return { killed, failed };
}
