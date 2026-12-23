// node-daemon/provider_temp.mjs — Per-run isolated TMPDIR + free-disk guard
// (F17-Δ4 #1, adapted from openbot-hub/openbot `src/backend/provider-temp.ts`).
//
// Prevents concurrent runs on the same node from colliding in shared temp
// directories, fails loudly before spawn when free disk drops below the
// threshold (default 1 GiB), cleans up on run exit, and sweeps stale `run-*`
// directories left behind by crashes on daemon startup.

import { mkdirSync, mkdtempSync, readdirSync, rmSync, statSync, statfsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export const DEFAULT_MIN_FREE_BYTES = 1024 ** 3; // 1 GiB

export class ProviderTempDiskSpaceError extends Error {
  constructor(message, { availableBytes, requiredBytes, root } = {}) {
    super(message);
    this.name = 'ProviderTempDiskSpaceError';
    this.code = 'temp_disk_space';
    this.availableBytes = availableBytes;
    this.requiredBytes = requiredBytes;
    this.root = root;
  }
}

export function minFreeBytesFromEnv(env = process.env) {
  const raw = env.AEGIS_PROVIDER_TEMP_MIN_FREE_BYTES;
  if (raw === undefined || raw === '') return DEFAULT_MIN_FREE_BYTES;
  const n = Number(raw);
  return Number.isFinite(n) && n >= 0 ? Math.trunc(n) : DEFAULT_MIN_FREE_BYTES;
}

export function defaultTempRoot(env = process.env) {
  return env.AEGIS_PROVIDER_TEMP_ROOT || join(env.TMPDIR || tmpdir(), 'aegis-run-tmp');
}

export function freeDiskBytes(path) {
  const fsInfo = statfsSync(path);
  return Number(fsInfo.bavail) * Number(fsInfo.bsize);
}

/**
 * Create an isolated temp directory for a single run and verify sufficient
 * free disk space before spawning the agent CLI.
 *
 * @param {{root?: string, prefix?: string, minFreeBytes?: number, diskFreeFn?: (p: string) => number, env?: object}} [opts]
 * @returns {{dir: string, env: {TMP: string, TEMP: string, TMPDIR: string}, cleanup: () => void}}
 */
export function createRunTemp(opts = {}) {
  const env = opts.env || process.env;
  const root = opts.root || defaultTempRoot(env);
  const minFreeBytes = opts.minFreeBytes ?? minFreeBytesFromEnv(env);
  const getFree = opts.diskFreeFn ?? freeDiskBytes;

  mkdirSync(root, { recursive: true, mode: 0o700 });

  if (minFreeBytes > 0) {
    const available = getFree(root);
    if (available < minFreeBytes) {
      throw new ProviderTempDiskSpaceError(
        `insufficient disk space in ${root}: ${available} bytes free, need >= ${minFreeBytes}`,
        { availableBytes: available, requiredBytes: minFreeBytes, root },
      );
    }
  }

  const prefix = (opts.prefix || 'run-').replace(/[^a-zA-Z0-9_-]/g, '');
  const dir = mkdtempSync(join(root, prefix));
  let cleaned = false;

  const cleanup = () => {
    if (cleaned) return;
    cleaned = true;
    try {
      rmSync(dir, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
    } catch { /* best-effort cleanup */ }
  };

  return {
    dir,
    env: { TMP: dir, TEMP: dir, TMPDIR: dir },
    cleanup,
  };
}

/**
 * Sweep stale `run-*` directories left behind by crashed runs.
 * Only deletes entries older than `maxAgeMs` (default 1 hour; 0 deletes all).
 *
 * @param {string} root
 * @param {{maxAgeMs?: number, nowMs?: number}} [opts]
 * @returns {string[]} removed directory names
 */
export function sweepProviderTemp(root, opts = {}) {
  const maxAgeMs = opts.maxAgeMs ?? 60 * 60_000;
  const nowMs = opts.nowMs ?? Date.now();
  const removed = [];
  let entries;
  try {
    entries = readdirSync(root, { withFileTypes: true });
  } catch {
    return removed;
  }
  for (const ent of entries) {
    if (!ent.isDirectory() || !ent.name.startsWith('run-')) continue;
    const full = join(root, ent.name);
    try {
      if (maxAgeMs > 0) {
        const st = statSync(full);
        if (nowMs - st.mtimeMs < maxAgeMs) continue;
      }
      rmSync(full, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
      removed.push(ent.name);
    } catch { /* best-effort sweep */ }
  }
  return removed;
}
