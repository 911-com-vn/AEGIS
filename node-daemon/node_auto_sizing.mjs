// node-daemon/node_auto_sizing.mjs — Hardware-aware automatic node sizing for
// Linux and Windows VPS hosts (zero external dependencies).
//
// Calibrated from live AEGIS benchmarks:
//   - Linux native: ~100-250 MiB/agent session, ~1.3 GiB + 3.5 vCPU per Go verify
//     container, ~25-30% OS/infra baseline RAM.
//   - Windows/WSL2: ~150-350 MiB/ACP session, higher OS+WSL2 baseline (~70% RAM),
//     slower Win32 spawn; conservative cap & lower scheduling weight so Foreman
//     prefers Linux workers first while still warming 1-2 ACP processes.
//
// Activation:
//   - Set `AEGIS_NODE_AUTO_SIZING=1` to auto-size all unset (or `auto`) knobs.
//   - Or set individual vars to `auto`:
//       AEGIS_NODE_MAX_CONCURRENCY=auto
//       AEGIS_VERIFY_MAX_CONCURRENCY=auto
//       AEGIS_ACP_POOL_MAX_IDLE=auto
//       AEGIS_NODE_WEIGHT=auto
//   Explicit numeric values always take precedence over auto-calculated values.

import { cpus, freemem, totalmem } from 'node:os';
import { MAX_NODE_CONCURRENCY, MAX_NODE_WEIGHT, parseNodeCapacity } from './scheduler_guard.mjs';
import { MAX_VERIFY_CONCURRENCY, parseVerifyMaxConcurrency } from './verify_semaphore.mjs';
import { parseAcpPoolConfig } from './executors/acp_pool.mjs';

const GiB = 1024 * 1024 * 1024;
const MAX_AUTO_ACP_POOL = 12;

function clamp(n, min, max) {
  return Math.min(max, Math.max(min, Math.trunc(n)));
}

function isAutoToken(val) {
  return String(val ?? '').trim().toLowerCase() === 'auto';
}

function isUnset(val) {
  return val === undefined || val === null || String(val).trim() === '';
}

/**
 * Compute hardware-calibrated defaults for a Linux or Windows host.
 * @param {{
 *   platform?: string,
 *   totalBytes?: number,
 *   freeBytes?: number,
 *   cpuCount?: number,
 * }} [hw]
 */
export function computeAutoNodeProfile(hw = {}) {
  const platform = String(hw.platform || process.platform || 'linux').toLowerCase();
  const totalBytes = Number.isFinite(hw.totalBytes) && hw.totalBytes > 0 ? hw.totalBytes : (totalmem() || 8 * GiB);
  const freeBytes = Number.isFinite(hw.freeBytes) && hw.freeBytes > 0 ? hw.freeBytes : (freemem() || Math.floor(totalBytes * 0.5));
  const cpuCount = Math.max(1, Number.isFinite(hw.cpuCount) && hw.cpuCount > 0 ? Math.floor(hw.cpuCount) : (cpus()?.length || 4));
  const totalGiB = totalBytes / GiB;
  const freeGiB = freeBytes / GiB;

  if (platform === 'win32') {
    // Windows VPS (OS + WSL2 + Docker consumes ~65-75% RAM baseline).
    // Respect both total RAM share (30%) and live free RAM headroom (70%).
    const usableGiB = Math.max(1, Math.min(totalGiB * 0.30, freeGiB * 0.70));
    const maxConcurrency = clamp(Math.floor(usableGiB), 1, Math.min(8, Math.max(1, Math.floor(cpuCount / 2))));
    const verifyMaxConcurrency = clamp(Math.floor(usableGiB / 3.0), 1, 2);
    const acpPoolMaxIdle = clamp(Math.min(2, maxConcurrency), 1, 4);
    const weight = clamp(Math.round(30 + totalGiB * 1.2), 30, 120);
    return {
      platform,
      cpuCount,
      totalGiB: Number(totalGiB.toFixed(1)),
      freeGiB: Number(freeGiB.toFixed(1)),
      maxConcurrency,
      verifyMaxConcurrency,
      acpPoolMaxIdle,
      weight,
    };
  }

  // Linux / macOS native host: ~75% usable RAM target, ~1.35 sessions/usable GiB
  // capped by 2x vCPU and MAX_NODE_CONCURRENCY.
  const usableGiB = Math.max(1.5, totalGiB * 0.75);
  const maxConcurrency = clamp(
    Math.round(usableGiB * 1.35),
    2,
    Math.min(MAX_NODE_CONCURRENCY, Math.max(2, cpuCount * 2)),
  );
  // Each Go compile+test verify container uses ~1.3-1.5 GiB RAM + ~2.5-3.5 vCPU.
  const verifyByRam = Math.floor(totalGiB / 3.8);
  const verifyByCpu = Math.floor(cpuCount / 2.5);
  const verifyMaxConcurrency = clamp(Math.min(verifyByRam, verifyByCpu), 1, Math.min(MAX_VERIFY_CONCURRENCY, 10));
  const acpPoolMaxIdle = clamp(Math.floor(maxConcurrency / 2), 1, MAX_AUTO_ACP_POOL);
  const weight = clamp(Math.round(50 + totalGiB * 6.5), 60, 500);

  return {
    platform,
    cpuCount,
    totalGiB: Number(totalGiB.toFixed(1)),
    freeGiB: Number(freeGiB.toFixed(1)),
    maxConcurrency,
    verifyMaxConcurrency,
    acpPoolMaxIdle,
    weight,
  };
}

/**
 * Resolve effective node sizing from `env`, blending explicit numeric overrides
 * with hardware auto-sizing when `AEGIS_NODE_AUTO_SIZING=1` or any knob is `auto`.
 *
 * When neither `AEGIS_NODE_AUTO_SIZING=1` nor any `auto` token is present,
 * returns exact legacy parser outputs (100% backward compatible).
 *
 * @param {Record<string, string|undefined>} [env]
 * @param {{ platform?: string, totalBytes?: number, freeBytes?: number, cpuCount?: number }} [hw]
 */
export function resolveNodeSizing(env = process.env, hw = {}) {
  const autoAll = String(env?.AEGIS_NODE_AUTO_SIZING ?? '').trim() === '1' ||
    String(env?.AEGIS_NODE_AUTO_SIZING ?? '').trim().toLowerCase() === 'true';

  const capAuto = isAutoToken(env?.AEGIS_NODE_MAX_CONCURRENCY) || (autoAll && isUnset(env?.AEGIS_NODE_MAX_CONCURRENCY));
  const weightAuto = isAutoToken(env?.AEGIS_NODE_WEIGHT) || (autoAll && isUnset(env?.AEGIS_NODE_WEIGHT));
  const verifyAuto = isAutoToken(env?.AEGIS_VERIFY_MAX_CONCURRENCY) || (autoAll && isUnset(env?.AEGIS_VERIFY_MAX_CONCURRENCY));
  const acpAuto = isAutoToken(env?.AEGIS_ACP_POOL_MAX_IDLE) || (autoAll && isUnset(env?.AEGIS_ACP_POOL_MAX_IDLE));

  const anyAuto = capAuto || weightAuto || verifyAuto || acpAuto;
  const legacyCap = parseNodeCapacity(env);
  const legacyVerify = parseVerifyMaxConcurrency(env);
  const legacyAcp = parseAcpPoolConfig(env);

  if (!anyAuto) {
    return {
      autoUsed: false,
      profile: null,
      maxConcurrency: legacyCap.maxConcurrency,
      weight: legacyCap.weight,
      verifyMaxConcurrency: legacyVerify,
      acpPoolConfig: legacyAcp,
    };
  }

  const profile = computeAutoNodeProfile(hw);
  return {
    autoUsed: true,
    profile,
    maxConcurrency: capAuto ? profile.maxConcurrency : legacyCap.maxConcurrency,
    weight: weightAuto ? profile.weight : legacyCap.weight,
    verifyMaxConcurrency: verifyAuto ? profile.verifyMaxConcurrency : legacyVerify,
    acpPoolConfig: {
      ...legacyAcp,
      maxIdle: acpAuto ? profile.acpPoolMaxIdle : legacyAcp.maxIdle,
    },
  };
}
