// node-daemon/scheduler_guard.mjs — Orca/OpenBot-inspired node capacity
// parsing and active dispatch backpressure guard (zero external dependencies).

export const MAX_NODE_CONCURRENCY = 64;
export const MAX_NODE_WEIGHT = 1000;
export const DEFAULT_MAX_RAM_USED_PCT = 92;
export const DEFAULT_MIN_FREE_DISK_BYTES = 2 * 1024 * 1024 * 1024; // 2 GiB
export const DEFAULT_AIMD_RAM_HIGH_PCT = 75;
export const DEFAULT_AIMD_RAM_COOL_PCT = 65;
export const DEFAULT_AIMD_LOAD_FACTOR = 1.5;
export const DEFAULT_AIMD_COOL_STREAK = 2;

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
 * Adaptive AIMD (Additive Increase, Multiplicative Decrease) concurrency
 * controller (OpenBot/Agno pattern):
 * - Halves effective concurrency (floor 1) when RAM >= 75% or load1m >= 1.5*vCPU.
 * - Steps effective concurrency up (+1, ceiling maxConcurrency) after 2
 *   consecutive cool samples (RAM < 65% and load1m < vCPU).
 */
export function createAdaptiveConcurrencyController({
  maxConcurrency = 0,
  enabled = true,
  ramHighPct = DEFAULT_AIMD_RAM_HIGH_PCT,
  ramCoolPct = DEFAULT_AIMD_RAM_COOL_PCT,
  loadHighFactor = DEFAULT_AIMD_LOAD_FACTOR,
  coolStreakTarget = DEFAULT_AIMD_COOL_STREAK,
} = {}) {
  const cap = Number.isFinite(maxConcurrency) && maxConcurrency > 0 ? Math.floor(maxConcurrency) : 0;
  let effectiveCap = cap;
  let coolStreak = 0;

  function sample(metrics = null) {
    if (!enabled || cap <= 1 || !metrics) return cap;
    const ramPct = Number(metrics.ramUsedPct ?? metrics.ram_used_pct ?? 0);
    const load1m = Number(metrics.load1m ?? metrics.cpu_pct ?? 0);
    const cpuCount = Math.max(1, Number(metrics.cpuCount ?? metrics.cpu_count ?? 1));
    const hot = (Number.isFinite(ramPct) && ramPct >= ramHighPct) ||
      (Number.isFinite(load1m) && load1m >= cpuCount * loadHighFactor);
    if (hot) {
      coolStreak = 0;
      effectiveCap = Math.max(1, Math.floor(effectiveCap / 2));
      return effectiveCap;
    }
    const cool = (Number.isFinite(ramPct) && ramPct < ramCoolPct) &&
      (Number.isFinite(load1m) && load1m < cpuCount);
    if (cool && effectiveCap < cap) {
      coolStreak += 1;
      if (coolStreak >= coolStreakTarget) {
        effectiveCap = Math.min(cap, effectiveCap + 1);
        coolStreak = 0;
      }
    } else {
      coolStreak = 0;
    }
    return effectiveCap;
  }

  return {
    sample,
    current: () => effectiveCap,
    max: () => cap,
  };
}

/**
 * Evaluate whether this node should actively refuse an incoming dispatch via
 * `refuseDispatch` so Gateway retries immediately on the next healthy node.
 */
export function evaluateDispatchBackpressure({
  activeRuns = 0,
  maxConcurrency = 0,
  effectiveCap = 0,
  metrics = null,
  maxRamUsedPct = DEFAULT_MAX_RAM_USED_PCT,
  minFreeDiskBytes = DEFAULT_MIN_FREE_DISK_BYTES,
} = {}) {
  if (maxConcurrency > 0 && activeRuns >= maxConcurrency) {
    return { refuse: true, reason: 'overloaded' };
  }
  if (effectiveCap > 0 && maxConcurrency > 0 && effectiveCap < maxConcurrency && activeRuns >= effectiveCap) {
    return { refuse: true, reason: 'adaptive_backpressure' };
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
