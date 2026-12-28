import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, rmSync, utimesSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorkspaceRestoreLock, pruneStaleWorktrees } from '../disk_cleanup.mjs';
import { evaluateSleepQualification } from '../sleep_safety.mjs';

test('pruneStaleWorktrees removes oldest unprotected dirs while honoring restore locks and activeKeys', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-disk-clean-'));
  const lockDir = mkdtempSync(join(tmpdir(), 'aegis-locks-'));
  try {
    const locks = createWorkspaceRestoreLock(lockDir);
    for (const [name, ageSec] of [['old_free', 300], ['old_locked', 200], ['active_wt', 100]]) {
      const d = join(root, name);
      mkdirSync(d);
      writeFileSync(join(d, 'blob.bin'), 'x'.repeat(2000));
      const t = new Date(Date.now() - ageSec * 1000);
      utimesSync(d, t, t);
    }
    const lk = locks.acquire('old_locked');
    const res = pruneStaleWorktrees({ rootDir: root, maxBytes: 4500, activeKeys: ['active_wt'], restoreLock: locks });
    assert.deepEqual(res.removed, ['old_free']);
    assert.ok(res.kept.includes('old_locked'));
    assert.ok(res.kept.includes('active_wt'));
    lk.release();
    assert.equal(locks.isLocked('old_locked'), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
    rmSync(lockDir, { recursive: true, force: true });
  }
});

test('evaluateSleepQualification blocks sleep when runs, outbox, leases, or cleanup are pending', () => {
  assert.deepEqual(evaluateSleepQualification({}), { safeToSleep: true, blockers: [] });
  const blocked = evaluateSleepQualification({ activeRuns: 1, pendingOutbox: 2, activeLeases: 1, cleanupPending: true });
  assert.equal(blocked.safeToSleep, false);
  assert.equal(blocked.blockers.length, 4);
});
