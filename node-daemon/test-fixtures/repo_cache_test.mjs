import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { ensureRepoMirror, resolveDependencyCacheMounts } from '../executors/repo_cache.mjs';
import { prepareWorkspace, promoteBranchSlot } from '../executors/workitem_workspace.mjs';
import { validateEgressAllowlist } from '../container.mjs';

function makeSourceRepo(root, owner, name) {
  const dir = join(root, owner, name);
  mkdirSync(dir, { recursive: true });
  execFileSync('git', ['init', '--quiet'], { cwd: dir });
  execFileSync('git', ['config', 'user.email', 'test@aegis.local'], { cwd: dir });
  execFileSync('git', ['config', 'user.name', 'AEGIS Test'], { cwd: dir });
  writeFileSync(join(dir, 'README.md'), 'v1\n', 'utf8');
  execFileSync('git', ['add', '.'], { cwd: dir });
  execFileSync('git', ['commit', '--quiet', '-m', 'init'], { cwd: dir });
  return dir;
}

test('ensureRepoMirror + prepareWorkspace branch_slot + promoteBranchSlot isolate and clean up losers', async () => {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-w3-test-'));
  const srcRoot = join(tmp, 'repos');
  const cacheDir = join(tmp, 'cache');
  const wiBase = join(tmp, 'workitems');
  try {
    const srcRepo = makeSourceRepo(srcRoot, 'acme', 'app');

    // 1. Bare mirror is created and updated cleanly.
    const mirror = await ensureRepoMirror({ cacheDir, owner: 'acme', name: 'app', sourcePath: srcRepo });
    assert.ok(existsSync(join(mirror, 'HEAD')));

    // 2. Prepare 3 isolated Best-of-3 branch slots from the local mirror.
    const mount = `${srcRoot}:/app/workspaces`;
    const slot1 = await prepareWorkspace({
      mount,
      spec: { work_item_id: 'wi_01ARZ3NDEKTSV4RRFFQ69G5FAV', repository: 'acme/app', branch_slot: 'attempt-1' },
      baseDir: wiBase,
      cacheDir,
    });
    const slot2 = await prepareWorkspace({
      mount,
      spec: { work_item_id: 'wi_01ARZ3NDEKTSV4RRFFQ69G5FAV', repository: 'acme/app', branch_slot: 'attempt-2' },
      baseDir: wiBase,
      cacheDir,
    });
    const slot3 = await prepareWorkspace({
      mount,
      spec: { work_item_id: 'wi_01ARZ3NDEKTSV4RRFFQ69G5FAV', repository: 'acme/app', branch_slot: 'attempt-3' },
      baseDir: wiBase,
      cacheDir,
    });
    assert.ok(slot1?.dir && slot2?.dir && slot3?.dir);
    assert.notEqual(slot1.dir, slot2.dir);
    assert.notEqual(slot2.dir, slot3.dir);

    // Each attempt writes its own distinct change.
    writeFileSync(join(slot1.dir, 'winner.txt'), 'from-attempt-1', 'utf8');
    writeFileSync(join(slot3.dir, 'winner.txt'), 'from-attempt-3', 'utf8');

    // 3. Promote attempt-3 and verify losers are deleted.
    const promoted = await promoteBranchSlot({
      baseDir: wiBase,
      workItemId: 'wi_01ARZ3NDEKTSV4RRFFQ69G5FAV',
      repoName: 'app',
      winnerSlot: 'attempt-3',
      loserSlots: ['attempt-1', 'attempt-2'],
    });
    assert.equal(readFileSync(join(promoted.dir, 'winner.txt'), 'utf8'), 'from-attempt-3');
    assert.equal(existsSync(slot1.dir), false);
    assert.equal(existsSync(slot2.dir), false);
    assert.equal(existsSync(slot3.dir), false);

    // Invalid branch_slot is rejected.
    const bad = await prepareWorkspace({
      mount,
      spec: { work_item_id: 'wi_01ARZ3NDEKTSV4RRFFQ69G5FAV', repository: 'acme/app', branch_slot: '../escape' },
      baseDir: wiBase,
      cacheDir,
    });
    assert.match(bad.error, /workspace_invalid_branch_slot/);
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('resolveDependencyCacheMounts returns read-only mounts for present language caches', () => {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-deps-cache-'));
  try {
    mkdirSync(join(tmp, 'deps', 'npm'), { recursive: true });
    mkdirSync(join(tmp, 'deps', 'gomod'), { recursive: true });
    const mounts = resolveDependencyCacheMounts({ cacheDir: tmp });
    assert.equal(mounts.length, 2);
    assert.ok(mounts.every((m) => m.endsWith(':ro')));
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

test('validateEgressAllowlist enforces HTTPS hostnames and rejects metadata/loopback/wildcards', () => {
  const ok = validateEgressAllowlist(['github.com', 'api.openai.com', 'api.github.com', 'github.com']);
  assert.equal(ok.ok, true);
  assert.deepEqual(ok.hosts, ['github.com', 'api.openai.com', 'api.github.com']);

  for (const bad of [
    [],
    ['169.254.169.254'],
    ['localhost'],
    ['metadata.google.internal'],
    ['*.openai.com'],
    ['https://github.com'],
    ['github.com:443'],
  ]) {
    const res = validateEgressAllowlist(bad);
    assert.equal(res.ok, false, `expected ${JSON.stringify(bad)} to be rejected`);
  }
});
