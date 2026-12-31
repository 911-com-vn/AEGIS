// node-daemon/scheduler_guard.mjs — Orca/OpenBot-inspired node capacity
// parsing and active dispatch backpressure guard (zero external dependencies).

export const MAX_NODE_CONCURRENCY = 64;
export const MAX_NODE_WEIGHT = 1000;
export const DEFAULT_MAX_RAM_USED_PCT = 92;
export const DEFAULT_MIN_FREE_DISK_BYTES = 2 * 1024 * 1024 * 1024; // 2 GiB

function clampInt(raw, min, max) {
  const n = Number(raw);
  if (!Number.isFinite(n) || n <= 0) return min;
  return Math.min(max, Math.max(min, Math.floor(n)));
}

/**
 * Parse clamped capacity & scheduling weight from node environment variables:
 *   AEGIS_NODE_MAX_CONCURRENCY (0 = unbounded legacy default, 1..64)
 *   AEGIS_NODE_WEIGHT          (0..1000; e.g. 100 for Linux native, 50 for Windows WSL2)
 */
export function parseNodeCapacity(env = process.env) {
  return {
    maxConcurrency: clampInt(env?.AEGIS_NODE_MAX_CONCURRENCY, 0, MAX_NODE_CONCURRENCY),
    weight: clampInt(env?.AEGIS_NODE_WEIGHT, 0, MAX_NODE_WEIGHT),
  };
}

/**
 * Evaluate whether this node should actively refuse an incoming dispatch via
 * `refuseDispatch` so Gateway retries immediately on the next healthy node.
 */
export function evaluateDispatchBackpressure({
  activeRuns = 0,
  maxConcurrency = 0,
  metrics = null,
  maxRamUsedPct = DEFAULT_MAX_RAM_USED_PCT,
  minFreeDiskBytes = DEFAULT_MIN_FREE_DISK_BYTES,
} = {}) {
  if (maxConcurrency > 0 && activeRuns >= maxConcurrency) {
    return { refuse: true, reason: 'overloaded' };
  }
  const ramPct = Number(metrics?.ramUsedPct ?? metrics?.ram_used_pct ?? 0);
  if (Number.isFinite(ramPct) && ramPct >= maxRamUsedPct) {
    return { refuse: true, reason: 'low_ram' };
  }
  const freeDisk = Number(metrics?.diskFreeBytes ?? metrics?.disk_free_bytes ?? 0);
  if (Number.isFinite(freeDisk) && freeDisk > 0 && freeDisk < minFreeDiskBytes) {
    return { refuse: true, reason: 'low_disk' };
  }
  return { refuse: false, reason: '' };
}
