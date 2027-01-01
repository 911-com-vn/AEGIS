// node-daemon/machine_metrics.mjs — F17-Δ13 #188:
// Real host RAM/disk/load metrics + alert thresholds for /admin/nodes.

import { statfsSync } from 'node:fs';
import { cpus, freemem, loadavg, totalmem } from 'node:os';

export function sampleDiskFreeBytes(diskPath = process.cwd()) {
  try {
    const st = statfsSync(diskPath || process.cwd());
    const bytes = Number(st.bavail) * Number(st.bsize);
    return Number.isFinite(bytes) && bytes >= 0 ? Math.trunc(bytes) : 0;
  } catch {
    return 0;
  }
}

export function sampleMachineMetrics({ ramWarnPct = 90, diskPath = process.cwd() } = {}) {
  const total = totalmem() || 1;
  const free = freemem();
  const usedPct = Number((((total - free) / total) * 100).toFixed(1));
  const load1m = Number((loadavg()[0] ?? 0).toFixed(2));
  const cpuCount = Math.max(1, cpus()?.length || 1);
  const diskFreeBytes = sampleDiskFreeBytes(diskPath);
  const alerts = [];
  if (usedPct >= ramWarnPct) alerts.push(`high_ram:${usedPct}%`);
  return { totalBytes: total, freeBytes: free, diskFreeBytes, ramUsedPct: usedPct, load1m, cpuCount, alerts };
}
