// node-daemon/executors/acp_pool.mjs — Warm Idle-Evict ACP Process Pool with
// Per-PID RSS Retire & Host RAM Pressure Eviction (OpenBot + PaperClip pattern).
//
// Security invariants:
//   1. Strict tenant/session isolation: pool key hashes
//      (workspaceId, sessionId, preset, flavor, model, toolProfile).
//      Runs without both workspaceId and sessionId are NEVER pooled.
//   2. Reuses `decideRuntimeReuse` from `acp_lifecycle.mjs`: a runtime is
//      saved ONLY when `cause === 'completed'` AND `hasUnrevokedRunToken === false`.
//   3. Per-PID RSS cap (default 512 MiB) retires bloated V8/Node ACP workers
//      after their turn completes, preventing slow memory leaks.

import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { decideRuntimeReuse } from './acp_lifecycle.mjs';

export const DEFAULT_ACP_POOL_MAX_IDLE = 0; // opt-in (e.g. 4 on Linux VPS)
export const DEFAULT_ACP_POOL_IDLE_TTL_MS = 5 * 60 * 1000; // 5m
export const DEFAULT_ACP_MAX_RSS_MB = 512;
export const DEFAULT_ACP_PRESSURE_RAM_PCT = 75;

/**
 * Parse ACP pool env config safely.
 * @param {Record<string, string|undefined>} [env]
 */
export function parseAcpPoolConfig(env = process.env) {
  const maxIdleRaw = Number(env?.AEGIS_ACP_POOL_MAX_IDLE);
  const maxIdle = Number.isFinite(maxIdleRaw) && maxIdleRaw > 0
    ? Math.min(32, Math.floor(maxIdleRaw))
    : DEFAULT_ACP_POOL_MAX_IDLE;

  const ttlRaw = Number(env?.AEGIS_ACP_POOL_IDLE_TTL_MS);
  const idleTtlMs = Number.isFinite(ttlRaw) && ttlRaw >= 10_000
    ? Math.min(30 * 60 * 1000, Math.floor(ttlRaw))
    : DEFAULT_ACP_POOL_IDLE_TTL_MS;

  const rssRaw = Number(env?.AEGIS_ACP_MAX_RSS_MB);
  const maxRssMb = Number.isFinite(rssRaw) && rssRaw >= 128
    ? Math.min(4096, Math.floor(rssRaw))
    : DEFAULT_ACP_MAX_RSS_MB;

  return { maxIdle, idleTtlMs, maxRssMb };
}

/**
 * Compute an isolated pool key. Returns '' if workspaceId or sessionId is empty
 * so anonymous/one-off runs are never pooled.
 */
export function buildAcpPoolKey({ workspaceId = '', sessionId = '', preset = '', flavor = '', model = '', toolProfile = '' } = {}) {
  const ws = String(workspaceId || '').trim();
  const sid = String(sessionId || '').trim();
  if (!ws || !sid) return '';
  const raw = [ws, sid, String(preset || '').trim(), String(flavor || '').trim(), String(model || '').trim(), String(toolProfile || '').trim()].join('\0');
  return createHash('sha256').update(raw).digest('hex').slice(0, 32);
}

/**
 * Read resident set size (MiB) of a child PID on Linux via /proc/<pid>/statm.
 * Returns 0 safely on Windows or if the process has already exited.
 * @param {number} pid
 * @returns {number}
 */
export function readProcessRssMb(pid) {
  const n = Number(pid);
  if (!Number.isInteger(n) || n <= 0) return 0;
  try {
    const statm = readFileSync(`/proc/${n}/statm`, 'utf8').trim().split(/\s+/);
    const residentPages = Number(statm[1] || 0);
    if (!Number.isFinite(residentPages) || residentPages <= 0) return 0;
    // Standard 4096-byte page size on x86_64/arm64 Linux
    return Math.round((residentPages * 4096) / (1024 * 1024));
  } catch {
    return 0;
  }
}

/**
 * Create an LRU + idle-TTL + RSS-capped warm ACP process pool.
 */
export function createAcpProcessPool({
  maxIdle = DEFAULT_ACP_POOL_MAX_IDLE,
  idleTtlMs = DEFAULT_ACP_POOL_IDLE_TTL_MS,
  maxRssMb = DEFAULT_ACP_MAX_RSS_MB,
  pressureRamPct = DEFAULT_ACP_PRESSURE_RAM_PCT,
  destroy = () => {},
  readRssMb = readProcessRssMb,
  now = Date.now,
} = {}) {
  /** @type {Map<string, { handle: any, pid: number, savedAt: number, timer: any }>} */
  const idle = new Map();
  let hits = 0;
  let misses = 0;
  let rssRetires = 0;
  let ttlEvictions = 0;
  let pressureEvictions = 0;

  function safeDestroy(handle) {
    try {
      destroy(handle);
    } catch { /* best-effort */ }
  }

  function evictKey(key, reason) {
    const rec = idle.get(key);
    if (!rec) return false;
    idle.delete(key);
    if (rec.timer) clearTimeout(rec.timer);
    if (reason === 'ttl') ttlEvictions += 1;
    if (reason === 'pressure') pressureEvictions += 1;
    safeDestroy(rec.handle);
    return true;
  }

  /**
   * Checkout a warm ACP runtime matching `key` (returns handle or null).
   */
  function checkout(key) {
    if (!key || maxIdle <= 0) {
      misses += 1;
      return null;
    }
    const rec = idle.get(key);
    if (!rec) {
      misses += 1;
      return null;
    }
    idle.delete(key);
    if (rec.timer) clearTimeout(rec.timer);
    hits += 1;
    return rec.handle;
  }

  /**
   * Check in a completed ACP runtime if it passes reuse, RSS, and host RAM guards.
   * Otherwise destroys it immediately.
   * @returns {{ saved: boolean, reason: string }}
   */
  function checkin(key, handle, { pid = 0, cause = 'completed', hasUnrevokedRunToken = true, hostRamUsedPct = 0 } = {}) {
    if (!handle) return { saved: false, reason: 'no_handle' };
    if (!key || maxIdle <= 0) {
      safeDestroy(handle);
      return { saved: false, reason: 'pool_disabled_or_unkeyed' };
    }
    const decision = decideRuntimeReuse({ candidate: handle, cause, hasUnrevokedRunToken });
    if (decision !== 'save') {
      safeDestroy(handle);
      return { saved: false, reason: 'reuse_denied' };
    }
    if (Number.isFinite(hostRamUsedPct) && hostRamUsedPct >= pressureRamPct) {
      pressureEvictions += 1;
      safeDestroy(handle);
      return { saved: false, reason: 'host_ram_pressure' };
    }
    const rssMb = pid > 0 ? readRssMb(pid) : 0;
    if (maxRssMb > 0 && rssMb > maxRssMb) {
      rssRetires += 1;
      safeDestroy(handle);
      return { saved: false, reason: `rss_retire:${rssMb}mb` };
    }
    // Replace existing entry for same key if any
    if (idle.has(key)) {
      evictKey(key, 'replace');
    }
    // LRU eviction: Map iteration order is insertion order (oldest first)
    while (idle.size >= maxIdle) {
      const oldestKey = idle.keys().next().value;
      if (oldestKey === undefined) break;
      evictKey(oldestKey, 'lru');
    }
    const timer = setTimeout(() => {
      evictKey(key, 'ttl');
    }, idleTtlMs);
    if (typeof timer.unref === 'function') timer.unref();
    idle.set(key, { handle, pid, savedAt: now(), timer });
    return { saved: true, reason: 'pooled' };
  }

  /**
   * Immediately evict all idle ACP runtimes when host RAM crosses pressure threshold.
   */
  function evictUnderPressure(hostRamUsedPct) {
    if (!Number.isFinite(hostRamUsedPct) || hostRamUsedPct < pressureRamPct) return 0;
    let count = 0;
    for (const key of Array.from(idle.keys())) {
      if (evictKey(key, 'pressure')) count += 1;
    }
    return count;
  }

  function closeAll() {
    for (const key of Array.from(idle.keys())) {
      evictKey(key, 'shutdown');
    }
  }

  const stats = () => ({
    maxIdle,
    idleCount: idle.size,
    hits,
    misses,
    rssRetires,
    ttlEvictions,
    pressureEvictions,
  });

  return { checkout, checkin, evictUnderPressure, closeAll, stats };
}
