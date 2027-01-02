// node-daemon/machine_metrics.mjs — pure host CPU/RAM/disk sampling for
// heartbeats and self-protection backpressure (R14: no child_process import).

import { statfsSync } from 'node:fs';
import { cpus, freemem, loadavg, totalmem } from 'node:os';

/**
 * Parse macOS `vm_stat` output to compute real reclaimable memory
 * (free + inactive + speculative + purgeable pages * page size).
 * Node's `os.freemem()` on darwin excludes inactive/purgeable file cache and
 * routinely reports ~99% used on healthy Macs, triggering false RAM circuit
 * breakers in the scheduler.
 */
export function parseDarwinVmStat(output, totalBytes) {
  if (typeof output !== 'string' || !output.trim()) return null;
  const pageMatch = output.match(/page size of (\d+) bytes/i);
  const pageSize = pageMatch ? Number(pageMatch[1]) : 16384;
  if (!Number.isFinite(pageSize) || pageSize <= 0) return null;
  const pages = (label) => {
    const m = output.match(new RegExp(`^${label}:\\s+(\\d+)\\.`, 'mi'));
    return m ? Number(m[1]) : 0;
  };
  const availPages =
    pages('Pages free') +
    pages('Pages inactive') +
    pages('Pages speculative') +
    pages('Pages purgeable');
  if (!Number.isFinite(availPages) || availPages <= 0) return null;
  const bytes = availPages * pageSize;
  return Number.isFinite(totalBytes) && totalBytes > 0 ? Math.min(totalBytes, bytes) : bytes;
}

export function sampleAvailableBytes(total = totalmem(), readDarwinVmStat = null) {
  if (process.platform === 'darwin' && typeof readDarwinVmStat === 'function') {
    try {
      const out = readDarwinVmStat();
      const parsed = parseDarwinVmStat(out, total);
      if (parsed !== null) return parsed;
    } catch { /* fall back to os.freemem() */ }
  }
  return freemem();
}

export function sampleDiskFreeBytes(diskPath = process.cwd()) {
  try {
    const st = statfsSync(diskPath || process.cwd());
    const bytes = Number(st.bavail) * Number(st.bsize);
    return Number.isFinite(bytes) && bytes >= 0 ? Math.floor(bytes) : 0;
  } catch {
    return 0;
  }
}

export function sampleMachineMetrics({ ramWarnPct = 90, diskPath = process.cwd(), readDarwinVmStat = null } = {}) {
  const total = totalmem() || 1;
  const free = sampleAvailableBytes(total, readDarwinVmStat);
  const usedPct = Number((((total - free) / total) * 100).toFixed(1));
  const load1m = Number((loadavg()[0] ?? 0).toFixed(2));
  const cpuCount = Math.max(1, cpus()?.length || 1);
  const diskFreeBytes = sampleDiskFreeBytes(diskPath);
  const alerts = [];
  if (usedPct >= ramWarnPct) alerts.push(`high_ram:${usedPct}%`);
  return { totalBytes: total, freeBytes: free, diskFreeBytes, ramUsedPct: usedPct, load1m, cpuCount, alerts };
}

/**
 * M2.3 (911-689): lightweight dual-trigger RSS spike detector.
 * A spike is reported when either
 *   - window_jump: RSS rose by >= deltaMb above the lowest sample of the last
 *     windowMs, or
 *   - retained: RSS stayed >= retainedMb on consecutive samples (callers
 *     record after a GC so this means memory the collector could not reclaim).
 * Events are edge-triggered: one per episode, not one per sample.
 * `record(rssBytes, atMs)` returns the spike event or null.
 */
export function createMemorySpikeTracker({ windowMs = 120000, deltaMb = 300, retainedMb = 512, now = Date.now, maxSamples = 64 } = {}) {
  const MB = 1024 * 1024;
  const deltaBytes = deltaMb * MB;
  const retainedBytes = retainedMb * MB;
  const window = Math.max(1, Number(windowMs) || 0);
  const cap = Math.max(2, Number(maxSamples) || 0);
  let samples = [];
  let retainedStreak = 0;
  const active = { window_jump: false, retained: false };

  return {
    record(rssBytes, atMs = now()) {
      if (typeof rssBytes !== 'number' || !Number.isFinite(rssBytes) || rssBytes < 0) return null;
      if (typeof atMs !== 'number' || !Number.isFinite(atMs)) return null;
      const cutoff = atMs - window;
      samples = samples.filter((s) => s.at >= cutoff);
      if (samples.length >= cap) samples = samples.slice(samples.length - cap + 1);

      const baselineBytes = samples.length ? Math.min(...samples.map((s) => s.rssBytes)) : rssBytes;
      const delta = rssBytes - baselineBytes;
      retainedStreak = rssBytes >= retainedBytes ? retainedStreak + 1 : 0;
      samples.push({ at: atMs, rssBytes });

      const reasons = [];
      if (delta >= deltaBytes) {
        if (!active.window_jump) reasons.push('window_jump');
        active.window_jump = true;
      } else {
        active.window_jump = false;
      }
      if (retainedStreak >= 2) {
        if (!active.retained) reasons.push('retained');
        active.retained = true;
      } else {
        active.retained = false;
      }
      if (!reasons.length) return null;
      return {
        type: 'memory_spike',
        reason: reasons[0],
        reasons,
        rssBytes,
        baselineBytes,
        deltaBytes: delta,
        retainedStreak,
        at: atMs,
      };
    },
    reset() {
      samples = [];
      retainedStreak = 0;
      active.window_jump = false;
      active.retained = false;
    },
    snapshot() {
      const last = samples[samples.length - 1];
      return {
        samples: samples.length,
        rssBytes: last ? last.rssBytes : null,
        retainedStreak,
        windowJumpActive: active.window_jump,
        retainedActive: active.retained,
      };
    },
  };
}
