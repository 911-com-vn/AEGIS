// node-daemon/staging_lease.mjs — Per-session staging lease manager
// (Paperclip Wave 1 adoption).
//
// Guarantees that at most one run for a given `session_id` stages into and
// uses a session workspace at a time. A concurrent second run for the same
// session queues cleanly until the first run finishes settlement and releases
// its lease. Optionally writes an advisory lockfile inside `leaseDir` so
// external tooling/diagnostics can inspect active session leases.

import { mkdirSync, unlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

function sanitizeSessionKey(sessionId) {
  return String(sessionId || '')
    .trim()
    .replace(/[^A-Za-z0-9._-]/g, '_')
    .slice(0, 96);
}

/**
 * Create a per-session staging lease manager.
 * @param {{ leaseDir?: string }} [opts]
 */
export function createStagingLeaseManager(opts = {}) {
  const leaseDir = opts.leaseDir || '';
  /** @type {Map<string, Promise<void>>} */
  const tails = new Map();
  /** @type {Set<string>} */
  const active = new Set();

  if (leaseDir) {
    try {
      mkdirSync(leaseDir, { recursive: true });
    } catch { /* best-effort; in-process serialization still holds */ }
  }

  function writeLockFile(key, runId) {
    if (!leaseDir) return null;
    const p = join(leaseDir, `${key}.lease.json`);
    try {
      mkdirSync(leaseDir, { recursive: true });
      writeFileSync(p, JSON.stringify({
        session_key: key,
        run_id: runId || '',
        pid: process.pid,
        acquired_at: new Date().toISOString(),
      }), { mode: 0o600 });
      return p;
    } catch {
      return null;
    }
  }

  function removeLockFile(lockPath) {
    if (!lockPath) return;
    try {
      unlinkSync(lockPath);
    } catch { /* already gone */ }
  }

  /**
   * Acquire an exclusive staging lease for `sessionId`.
   * If `sessionId` is empty, returns a no-op lease immediately.
   */
  async function acquire(sessionId, { runId = '' } = {}) {
    const key = sanitizeSessionKey(sessionId);
    if (!key) {
      return { sessionKey: '', release() {} };
    }

    const prev = tails.get(key) ?? Promise.resolve();
    let releaseTail;
    const next = new Promise((resolve) => {
      releaseTail = resolve;
    });
    const chained = prev.then(() => next);
    tails.set(key, chained);

    await prev;
    active.add(key);
    const lockPath = writeLockFile(key, runId);
    let released = false;

    return {
      sessionKey: key,
      release() {
        if (released) return;
        released = true;
        active.delete(key);
        removeLockFile(lockPath);
        if (tails.get(key) === chained) {
          tails.delete(key);
        }
        releaseTail();
      },
    };
  }

  /**
   * Run `fn` while holding the exclusive staging lease for `sessionId`.
   */
  async function withStagingLease(sessionId, fn, optsForAcquire = {}) {
    const lease = await acquire(sessionId, optsForAcquire);
    try {
      return await fn(lease);
    } finally {
      lease.release();
    }
  }

  return {
    acquire,
    withStagingLease,
    isActive(sessionId) {
      return active.has(sanitizeSessionKey(sessionId));
    },
    activeCount() {
      return active.size;
    },
  };
}
