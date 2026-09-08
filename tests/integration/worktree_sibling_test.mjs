// tests/integration/worktree_sibling_test.mjs — F8 Task 10.2
//
// Arch §13.3 — worktree is sibling of repo (NOT nested inside).
// Real git integration: init a repo, create a worktree, verify layout.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, rmSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorktree, parentOf } from '../../node-daemon/worktree.mjs';

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-f8-it-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['-C', dir, 'config', 'user.email', 'a@a']);
  execFileSync('git', ['-C', dir, 'config', 'user.name', 'a']);
  writeFileSync(join(dir, 'README.md'), '# test\n');
  execFileSync('git', ['-C', dir, 'add', '.']);
  execFileSync('git', ['-C', dir, 'commit', '-q', '-m', 'init']);
  return dir;
}

test('worktree path is sibling (arch §13.3)', () => {
  const repo = makeRepo();
  const wt = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-sibling' });
  try {
    assert.equal(wt.parentOfWorktree, parentOf(repo), 'worktree parent equals repo parent');
    assert.ok(!wt.path.startsWith(repo + '/'), 'worktree path is NOT inside repo');
    assert.ok(existsSync(wt.path), 'worktree path exists after create');
  } finally {
    try { execFileSync('git', ['-C', repo, 'worktree', 'remove', '--force', wt.path], { stdio: 'ignore' }); } catch {}
    try { rmSync(repo, { recursive: true, force: true }); } catch {}
  }
});
