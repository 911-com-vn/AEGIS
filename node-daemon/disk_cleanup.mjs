// node-daemon/disk_cleanup.mjs — Recoverable disk cleanup & workspace restore
// locks (Paperclip Wave 7 #8).
import { mkdirSync, readdirSync, rmSync, statSync, unlinkSync, writeFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';

export function createWorkspaceRestoreLock(lockDir) {
  mkdirSync(lockDir, { recursive: true });
  return {
    acquire(key) {
      const safe = String(key || '').replace(/[^A-Za-z0-9._-]/g, '_');
      const p = join(lockDir, `${safe}.restore.lock`);
      writeFileSync(p, JSON.stringify({ key: safe, pid: process.pid, at: new Date().toISOString() }), { flag: 'wx' });
      return {
        path: p,
        release() {
          try { unlinkSync(p); } catch { /* already gone */ }
        },
      };
    },
    isLocked(key) {
      const safe = String(key || '').replace(/[^A-Za-z0-9._-]/g, '_');
      return existsSync(join(lockDir, `${safe}.restore.lock`));
    },
  };
}

function dirSizeBytes(dir) {
  let total = 0;
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, ent.name);
    if (ent.isDirectory()) total += dirSizeBytes(p);
    else {
      try { total += statSync(p).size; } catch { /* skip */ }
    }
  }
  return total;
}

/**
 * Prune oldest inactive worktree directories under `rootDir` until total size
 * drops below `maxBytes`, never deleting entries in `activeKeys` or held by
 * `restoreLock`.
 */
export function pruneStaleWorktrees({ rootDir, maxBytes, activeKeys = [], restoreLock = null }) {
  if (!rootDir || !existsSync(rootDir)) return { removed: [], kept: [], totalBytes: 0 };
  const active = new Set(activeKeys.map((k) => String(k)));
  const entries = readdirSync(rootDir, { withFileTypes: true })
    .filter((d) => d.isDirectory())
    .map((d) => {
      const full = join(rootDir, d.name);
      const st = statSync(full);
      return { name: d.name, full, mtimeMs: st.mtimeMs, bytes: dirSizeBytes(full) };
    })
    .sort((a, b) => a.mtimeMs - b.mtimeMs); // oldest first

  let totalBytes = entries.reduce((sum, e) => sum + e.bytes, 0);
  const removed = [];
  const kept = [];
  for (const e of entries) {
    const protectedEntry = active.has(e.name) || Boolean(restoreLock?.isLocked?.(e.name));
    if (totalBytes > maxBytes && !protectedEntry) {
      rmSync(e.full, { recursive: true, force: true });
      totalBytes -= e.bytes;
      removed.push(e.name);
    } else {
      kept.push(e.name);
    }
  }
  return { removed, kept, totalBytes };
}
