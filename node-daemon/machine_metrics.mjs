// node-daemon/machine_metrics.mjs — host CPU/RAM/disk sampling for heartbeats
// and self-protection backpressure.

import { execFileSync } from 'node:child_process';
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

export function sampleAvailableBytes(total = totalmem()) {
  if (process.platform === 'darwin') {
    try {
      const out = execFileSync('/usr/bin/vm_stat', [], { encoding: 'utf8', timeout: 1500 });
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

export function sampleMachineMetrics({ ramWarnPct = 90, diskPath = process.cwd() } = {}) {
  const total = totalmem() || 1;
  const free = sampleAvailableBytes(total);
  const usedPct = Number((((total - free) / total) * 100).toFixed(1));
  const load1m = Number((loadavg()[0] ?? 0).toFixed(2));
  const cpuCount = Math.max(1, cpus()?.length || 1);
  const diskFreeBytes = sampleDiskFreeBytes(diskPath);
  const alerts = [];
  if (usedPct >= ramWarnPct) alerts.push(`high_ram:${usedPct}%`);
  return { totalBytes: total, freeBytes: free, diskFreeBytes, ramUsedPct: usedPct, load1m, cpuCount, alerts };
}
