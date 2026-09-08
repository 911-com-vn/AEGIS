// node-daemon/test-fixtures/worktree_test.mjs
// F8 worktree path layout tests (Task 2). Run with: `node --test test-fixtures/worktree_test.mjs`
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, existsSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorktree, parentOf } from '../worktree.mjs';

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-wt-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['-C', dir, 'config', 'user.email', 'a@a']);
  execFileSync('git', ['-C', dir, 'config', 'user.name', 'a']);
  writeFileSync(join(dir, 'README.md'), '# test\n');
  execFileSync('git', ['-C', dir, 'add', '.']);
  execFileSync('git', ['-C', dir, 'commit', '-q', '-m', 'init']);
  return dir;
}

function cleanup(repo, slug) {
  const wtPath = join(parentOf(repo), '.aegis-worktrees', 'ws_test', slug);
  try { execFileSync('git', ['-C', repo, 'worktree', 'remove', '--force', wtPath], { stdio: 'ignore' }); } catch {}
  try { rmSync(repo, { recursive: true, force: true }); } catch {}
}

test('worktree path is sibling of repo (not nested)', () => {
  const repo = makeRepo();
  const wt = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-1' });
  try {
    assert.equal(wt.parentOfWorktree, parentOf(repo), 'worktree parent must equal repo parent');
    assert.ok(!wt.path.startsWith(repo + '/'), 'worktree must NOT be inside repo');
  } finally {
    cleanup(repo, 'eng-1');
  }
});

test('worktree.create calls git worktree add (smoke)', () => {
  const repo = makeRepo();
  const wt = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-2' });
  try {
    assert.ok(existsSync(wt.path), 'worktree path must exist after create');
    assert.ok(!wt.reused, 'first create should not be reused');
  } finally {
    cleanup(repo, 'eng-2');
  }
});

test('worktree.create is idempotent on retry (reused=true)', () => {
  const repo = makeRepo();
  const a = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-3' });
  const b = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-3' });
  try {
    assert.ok(a.reused === false);
    assert.ok(b.reused === true, 'second call should be reused');
    assert.equal(a.path, b.path);
  } finally {
    cleanup(repo, 'eng-3');
  }
});
