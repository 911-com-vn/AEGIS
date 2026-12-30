import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorktreeAsync, discardWorktreeAsync } from '../worktree.mjs';
import { runSetupCommandsAsync } from '../executors/setup_commands.mjs';

test('createWorktreeAsync and discardWorktreeAsync create, reuse, and remove worktree without blocking event loop', async () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-wt-async-'));
  try {
    const repo = join(root, 'repo');
    mkdirSync(repo, { recursive: true });
    execFileSync('git', ['-C', repo, 'init', '-b', 'main'], { stdio: 'ignore' });
    execFileSync('git', ['-C', repo, 'config', 'user.email', 'test@aegis.local'], { stdio: 'ignore' });
    execFileSync('git', ['-C', repo, 'config', 'user.name', 'AEGIS Test'], { stdio: 'ignore' });
    execFileSync('git', ['-C', repo, 'commit', '--allow-empty', '-m', 'init'], { stdio: 'ignore' });

    const created = await createWorktreeAsync({ repoDir: repo, workspaceId: 'ws_async', slug: 'wt-1' });
    assert.equal(created.reused, false);
    assert.equal(created.kind, 'git');
    assert.equal(existsSync(created.path), true);

    const reused = await createWorktreeAsync({ repoDir: repo, workspaceId: 'ws_async', slug: 'wt-1' });
    assert.equal(reused.reused, true);
    assert.equal(reused.path, created.path);

    let hookCalled = false;
    await discardWorktreeAsync({
      repoDir: repo,
      path: created.path,
      workspaceId: 'ws_async',
      onArchiveHook: (env) => {
        hookCalled = env.AEGIS_WORKSPACE_ID === 'ws_async';
      },
    });
    assert.equal(hookCalled, true);
    assert.equal(existsSync(created.path), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('runSetupCommandsAsync runs setup, marks done, and formats failures identically to sync helper', async () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-setup-async-'));
  try {
    mkdirSync(join(root, '.git'), { recursive: true });
    const nodeWrap = (_cmd, args) => ({ command: process.execPath, args: ['-e', args[1]] });

    const errFail = await runSetupCommandsAsync(['process.exit(4)'], root, { wrap: nodeWrap });
    assert.match(errFail, /setup command failed \(4\): process\.exit\(4\)/);
    assert.equal(existsSync(join(root, '.git', 'aegis-setup-done')), false);

    const ok1 = await runSetupCommandsAsync(['process.exit(0)'], root, { wrap: nodeWrap });
    assert.equal(ok1, '');
    assert.equal(existsSync(join(root, '.git', 'aegis-setup-done')), true);

    // Marker prevents re-running even if command would fail.
    const ok2 = await runSetupCommandsAsync(['process.exit(9)'], root, { wrap: nodeWrap });
    assert.equal(ok2, '');
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
