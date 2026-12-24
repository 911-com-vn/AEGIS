// node-daemon/machine_metrics.mjs — F17-Δ13 #188:
// Real host RAM/uptime metrics + alert thresholds for /admin/nodes.

import { freemem, loadavg, totalmem } from 'node:os';

export function sampleMachineMetrics({ ramWarnPct = 90 } = {}) {
  const total = totalmem() || 1;
  const free = freemem();
  const usedPct = Number((((total - free) / total) * 100).toFixed(1));
  const load1m = Number((loadavg()[0] ?? 0).toFixed(2));
  const alerts = [];
  if (usedPct >= ramWarnPct) alerts.push(`high_ram:${usedPct}%`);
  return { totalBytes: total, freeBytes: free, ramUsedPct: usedPct, load1m, alerts };
}
