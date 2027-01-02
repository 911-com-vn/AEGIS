import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';

import {
  HiddenEditsError,
  refuseRemovalWithHiddenEdits,
  seedWorktreeWithCoW,
} from '../worktree_safety.mjs';
import {
  createPromptJournal,
  recoverPendingDispatches,
} from '../prompt_journal.mjs';
import {
  ByteTailBuffer,
  createPriorityOutbox,
} from '../priority_outbox.mjs';

test('refuseRemovalWithHiddenEdits blocks deletion when skip-worktree file is modified', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-wt-hidden-'));
  try {
    execFileSync('git', ['init'], { cwd: tmp, stdio: 'pipe' });
    execFileSync('git', ['config', 'user.email', 'test@aegis.local'], { cwd: tmp, stdio: 'pipe' });
    execFileSync('git', ['config', 'user.name', 'AEGIS Test'], { cwd: tmp, stdio: 'pipe' });
    const target = path.join(tmp, 'config.txt');
    fs.writeFileSync(target, 'original=1\n');
    execFileSync('git', ['add', 'config.txt'], { cwd: tmp, stdio: 'pipe' });
    execFileSync('git', ['commit', '-m', 'init'], { cwd: tmp, stdio: 'pipe' });

    // Clean repo passes.
    assert.equal(refuseRemovalWithHiddenEdits(tmp, { runExec: execFileSync }).ok, true);

    // Mark skip-worktree and mutate file -> MUST refuse removal.
    execFileSync('git', ['update-index', '--skip-worktree', 'config.txt'], { cwd: tmp, stdio: 'pipe' });
    fs.writeFileSync(target, 'original=2-local-secret-edit\n');

    assert.throws(
      () => refuseRemovalWithHiddenEdits(tmp, { runExec: execFileSync }),
      (err) => err instanceof HiddenEditsError && err.code === 'HIDDEN_EDITS_REFUSED' && err.entries.some((e) => e.path === 'config.txt'),
    );
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test('seedWorktreeWithCoW falls back safely to git worktree on win32 or CoW failure', () => {
  let fellBack = false;
  const winRes = seedWorktreeWithCoW('/src', '/dst', {
    platform: 'win32',
    fallbackFn: () => { fellBack = true; },
  });
  assert.equal(winRes.strategy, 'git_worktree_fallback');
  assert.equal(fellBack, true);

  let linuxFellBack = false;
  const linuxRes = seedWorktreeWithCoW('/src', '/dst', {
    platform: 'linux',
    runExec: () => { throw new Error('EOPNOTSUPP'); },
    fallbackFn: () => { linuxFellBack = true; },
  });
  assert.equal(linuxRes.strategy, 'git_worktree_fallback');
  assert.equal(linuxFellBack, true);
});

test('2-record fsync prompt journal prevents duplicate dispatch after crash', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-pjournal-'));
  const jpath = path.join(tmp, 'prompts.jsonl');
  try {
    const j = createPromptJournal(jpath);
    j.recordReceived('p_001', { run_id: 'r1' });
    j.recordDispatched('p_001', { run_id: 'r1' });
    j.recordReceived('p_002', { run_id: 'r1' }); // crash before dispatched

    const rec = recoverPendingDispatches(jpath);
    assert.deepEqual(rec.dispatched, ['p_001']);
    assert.equal(rec.pending.length, 1);
    assert.equal(rec.pending[0].prompt_id, 'p_002');
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test('P0 terminal events are never dropped even when log buffer is saturated', () => {
  const outbox = createPriorityOutbox({ maxLogItems: 3 });
  for (let i = 0; i < 10; i++) {
    outbox.enqueue({ subject: 'aegis.v1.ws.run.log', seq: i });
  }
  outbox.enqueue({ subject: 'aegis.v1.ws.run.completed', seq: 11 });

  const st = outbox.stats();
  assert.equal(st.p0Count, 1);
  assert.equal(st.logCount, 3);
  assert.equal(st.droppedLogs, 7);

  const drained = outbox.drain();
  assert.equal(drained[0].subject, 'aegis.v1.ws.run.completed');
  assert.equal(drained.length, 4);
});

test('ByteTailBuffer preserves tail bytes and trims orphaned UTF-8 leading continuation bytes', () => {
  const tb = new ByteTailBuffer(16);
  // Multi-byte Vietnamese UTF-8 text > 16 bytes
  tb.push('Xin chào thế giới AEGIS 2027!');
  const out = tb.toString();
  assert.equal(tb.truncated, true);
  assert.ok(out.endsWith('AEGIS 2027!'));
  assert.ok(!out.includes('\uFFFD'), `unexpected UTF-8 replacement char in ${out}`);
});
