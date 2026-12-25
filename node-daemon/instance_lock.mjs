// node-daemon/instance_lock.mjs — F17-Δ13 #181:
// Exclusive per-node-id lock file preventing two daemons from colliding on state.

import { existsSync, mkdirSync, readFileSync, rmSync } from 'node:fs';
import { dirname } from 'node:path';
import { writeAtomicJson } from './atomic_json.mjs';

function isPidAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return err?.code === 'EPERM';
  }
}

export function acquireInstanceLock(lockPath, { pid = process.pid, nodeId = 'default' } = {}) {
  mkdirSync(dirname(lockPath), { recursive: true, mode: 0o700 });
  if (existsSync(lockPath)) {
    try {
      const existing = JSON.parse(readFileSync(lockPath, 'utf8'));
      if (existing?.pid && existing.pid !== pid && isPidAlive(existing.pid)) {
        return { ok: false, holderPid: existing.pid, reason: 'already_locked' };
      }
    } catch { /* stale/corrupt lock -> reclaim */ }
  }
  writeAtomicJson(lockPath, { pid, nodeId, acquiredAt: new Date().toISOString() }, { mode: 0o600 });
  return {
    ok: true,
    release() {
      try {
        const cur = JSON.parse(readFileSync(lockPath, 'utf8'));
        if (cur?.pid === pid) rmSync(lockPath, { force: true });
      } catch { /* already gone */ }
    },
  };
}
