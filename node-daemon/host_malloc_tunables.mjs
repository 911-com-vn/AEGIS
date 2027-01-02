// node-daemon/host_malloc_tunables.mjs — F17-Δ7 #35:
// Set glibc malloc mmap threshold for Linux/WSL host daemons (~40MB RSS saved)
// and strip it before spawning child agents/shells/git (adapted from Orca
// `src/main/memory/host-malloc-tunables.ts`).
// M2.3 (911-689): malloc_trim(0) may only run when VmSwap is explicitly 0 kB;
// trimming a swapped-out heap forces page-ins and thrashes swap.

import { readFileSync } from 'node:fs';

export const HOST_MALLOC_TUNABLES = 'glibc.malloc.mmap_threshold=16384';
export const GLIBC_TUNABLES_ENV = 'GLIBC_TUNABLES';
export const HOST_MALLOC_TUNABLES_MARKER = 'AEGIS_HOST_MALLOC_TUNABLES';

export function applyHostMallocTunables(env = {}) {
  if (env[GLIBC_TUNABLES_ENV]) return { ...env };
  return {
    ...env,
    [GLIBC_TUNABLES_ENV]: HOST_MALLOC_TUNABLES,
    [HOST_MALLOC_TUNABLES_MARKER]: HOST_MALLOC_TUNABLES,
  };
}

export function stripHostMallocTunablesForChild(env = {}) {
  const out = { ...env };
  if (out[HOST_MALLOC_TUNABLES_MARKER]) {
    if (out[GLIBC_TUNABLES_ENV] === out[HOST_MALLOC_TUNABLES_MARKER]) {
      delete out[GLIBC_TUNABLES_ENV];
    }
    delete out[HOST_MALLOC_TUNABLES_MARKER];
  }
  return out;
}

/** VmSwap (kB) from /proc/self/status text; null when missing, duplicated or malformed. */
export function parseVmSwapKb(procStatusText) {
  if (typeof procStatusText !== 'string') return null;
  const lines = procStatusText.split(/\r?\n/).filter((line) => /^[ \t]*VmSwap:/.test(line));
  if (lines.length !== 1) return null;
  const m = lines[0].match(/^[ \t]*VmSwap:[ \t]*(\d+)[ \t]*kB[ \t]*$/);
  if (!m) return null;
  const kb = Number(m[1]);
  return Number.isSafeInteger(kb) ? kb : null;
}

/** Fail-closed: true only when VmSwap is explicitly 0 kB. */
export function isSafeToMallocTrim(procStatusText) {
  return parseVmSwapKb(procStatusText) === 0;
}

const readSelfProcStatus = () => { try { return readFileSync('/proc/self/status', 'utf8'); } catch { return null; } };

/**
 * The only entry point for glibc malloc_trim: runs the injected `trim(0)` only
 * when VmSwap is 0 kB. Returns { trimmed, vmSwapKb } or { trimmed: false, reason }.
 */
export function maybeMallocTrim({ procStatusText = null, readProcStatus = readSelfProcStatus, trim = null } = {}) {
  let text = procStatusText;
  if (text === null) {
    try {
      text = readProcStatus();
    } catch {
      text = null;
    }
  }
  const vmSwapKb = parseVmSwapKb(text);
  if (vmSwapKb !== 0) return { trimmed: false, reason: 'swap_guard' };
  if (typeof trim !== 'function') return { trimmed: false, reason: 'no_trim_backend' };
  try {
    trim(0);
  } catch {
    return { trimmed: false, reason: 'trim_failed' };
  }
  return { trimmed: true, vmSwapKb: 0 };
}
