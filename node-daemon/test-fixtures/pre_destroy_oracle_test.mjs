// node-daemon/test-fixtures/pre_destroy_oracle_test.mjs — [911-687][M2.1]
// Pre-destroy commit reachability oracle (vmCommitsOnRemotes), StopAndRetain
// and tri-state liveness. Deterministic: real temp git repos + injected execGit.

import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { checkVmCommitsOnRemotes, classifyRunLiveness } from '../pre_destroy_oracle.mjs';
import { shouldBurstIdleExit, evaluateBurstIdleExit } from '../idle_restart.mjs';

const GIT_ID = ['-c', 'user.name=AEGIS Oracle Test', '-c', 'user.email=oracle-test@example.invalid', '-c', 'commit.gpgsign=false'];
const git = (cwd, ...args) => execFileSync('git', [...GIT_ID, ...args], { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });

// Builds a work repo whose single commit is already pushed to a bare "remote".
function makeSyncedRepo() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-oracle-'));
  const remote = path.join(root, 'remote.git');
  const work = path.join(root, 'work');
  git(root, 'init', '--bare', remote);
  git(root, 'init', work);
  git(work, 'checkout', '-b', 'main');
  git(work, 'remote', 'add', 'origin', remote);
  fs.writeFileSync(path.join(work, 'a.txt'), 'one\n');
  git(work, 'add', 'a.txt');
  git(work, 'commit', '-m', 'base');
  git(work, 'push', 'origin', 'main');
  return { root, remote, work };
}

test('unpushed local commit -> stop_and_retain', async () => {
  const { work } = makeSyncedRepo();
  fs.writeFileSync(path.join(work, 'b.txt'), 'two\n');
  git(work, 'add', 'b.txt');
  git(work, 'commit', '-m', 'local only');
  const verdict = await checkVmCommitsOnRemotes(work);
  assert.equal(verdict.safeToDestroy, false);
  assert.equal(verdict.action, 'stop_and_retain');
  assert.equal(verdict.unpushedCommits.length, 1);
  assert.deepEqual(verdict.dirtyFiles, []);
  assert.match(verdict.reason, /unpushed/);
});

test('clean synced repo -> destroy', async () => {
  const { work } = makeSyncedRepo();
  const verdict = await checkVmCommitsOnRemotes(work);
  assert.equal(verdict.safeToDestroy, true);
  assert.equal(verdict.action, 'destroy');
  assert.deepEqual(verdict.unpushedCommits, []);
  assert.deepEqual(verdict.dirtyFiles, []);
});

test('dirty working tree -> stop_and_retain', async () => {
  const { work } = makeSyncedRepo();
  fs.writeFileSync(path.join(work, 'a.txt'), 'modified\n');
  fs.writeFileSync(path.join(work, 'untracked.txt'), 'x\n');
  const verdict = await checkVmCommitsOnRemotes(work);
  assert.equal(verdict.safeToDestroy, false);
  assert.equal(verdict.action, 'stop_and_retain');
  assert.deepEqual(verdict.unpushedCommits, []);
  assert.equal(verdict.dirtyFiles.length, 2);
  assert.ok(verdict.dirtyFiles.includes('a.txt'));
  assert.ok(verdict.dirtyFiles.includes('untracked.txt'));
  assert.match(verdict.reason, /dirty/);
});

test('git inspection error -> fail-closed stop_and_retain', async () => {
  const throwing = async () => { throw new Error('git exploded'); };
  const injected = await checkVmCommitsOnRemotes('/nonexistent', { execGit: throwing });
  assert.equal(injected.safeToDestroy, false);
  assert.equal(injected.action, 'stop_and_retain');
  assert.match(injected.reason, /git_error/);
  const real = await checkVmCommitsOnRemotes(path.join(os.tmpdir(), 'aegis-oracle-missing-dir'));
  assert.equal(real.safeToDestroy, false);
  assert.equal(real.action, 'stop_and_retain');
  // A second git call failing (status) must also fail closed.
  const statusFails = async (args) => {
    if (args[0] === 'status') throw new Error('status failed');
    return '';
  };
  const partial = await checkVmCommitsOnRemotes('/anywhere', { execGit: statusFails });
  assert.equal(partial.safeToDestroy, false);
  assert.equal(partial.action, 'stop_and_retain');
});

test('tri-state liveness: LIVE / EXITED / ORPHANED_UNVERIFIABLE', () => {
  const live = classifyRunLiveness({ heartbeatFresh: true, ownerGoneProof: false, sideEffects: true });
  assert.equal(live.state, 'LIVE');
  assert.equal(live.allowAutoRedispatch, false);

  const exited = classifyRunLiveness({ heartbeatFresh: false, ownerGoneProof: true, sideEffects: true });
  assert.equal(exited.state, 'EXITED');
  assert.equal(exited.allowAutoRedispatch, true);

  const orphan = classifyRunLiveness({ heartbeatFresh: false, ownerGoneProof: false, sideEffects: true });
  assert.equal(orphan.state, 'ORPHANED_UNVERIFIABLE');
  assert.equal(orphan.allowAutoRedispatch, false);

  // Lost heartbeat + proof on a read-only run: redispatch allowed without proof.
  const readOnly = classifyRunLiveness({ heartbeatFresh: false, ownerGoneProof: false, sideEffects: false });
  assert.equal(readOnly.state, 'EXITED');
  assert.equal(readOnly.allowAutoRedispatch, true);

  // Missing inputs must be conservative.
  assert.equal(classifyRunLiveness().state, 'ORPHANED_UNVERIFIABLE');
  assert.equal(classifyRunLiveness({}).allowAutoRedispatch, false);
});

test('idle_restart wiring: commitOracle blocks destructive idle exit', async () => {
  // Backward compatibility: existing signatures unchanged without a guard.
  assert.equal(shouldBurstIdleExit({ activeRuns: 0, idleMs: 1000, maxIdleMs: 1000 }), true);
  assert.equal(shouldBurstIdleExit({ activeRuns: 1, idleMs: 1000, maxIdleMs: 1000 }), false);
  assert.equal(shouldBurstIdleExit({ activeRuns: 0, idleMs: 10, maxIdleMs: 1000 }), false);

  const base = { activeRuns: 0, idleMs: 1000, maxIdleMs: 1000 };
  const retain = { safeToDestroy: false, action: 'stop_and_retain', unpushedCommits: ['abc'], dirtyFiles: [], reason: 'unpushed_commits' };
  const blocked = await evaluateBurstIdleExit({ ...base, repoDir: '/repo', commitOracle: async () => retain });
  assert.equal(blocked.exit, false);
  assert.equal(blocked.action, 'stop_and_retain');

  const throwing = await evaluateBurstIdleExit({ ...base, repoDir: '/repo', commitOracle: async () => { throw new Error('boom'); } });
  assert.equal(throwing.exit, false);
  assert.equal(throwing.action, 'stop_and_retain');

  const clean = await evaluateBurstIdleExit({ ...base, repoDir: '/repo', commitOracle: async () => ({ safeToDestroy: true, action: 'destroy' }) });
  assert.equal(clean.exit, true);
  assert.equal(clean.action, 'destroy');

  const noOracle = await evaluateBurstIdleExit(base);
  assert.equal(noOracle.exit, true);
  assert.equal(noOracle.action, 'destroy');

  const busy = await evaluateBurstIdleExit({ ...base, activeRuns: 2, commitOracle: async () => { throw new Error('must not run'); } });
  assert.equal(busy.exit, false);
  assert.equal(busy.action, 'none');
});

test('R14 boundary lint: git execution stays in its allowlisted home', () => {
  const lint = fileURLToPath(new URL('../../tests/lint/no_direct_broker_calls.mjs', import.meta.url));
  const res = spawnSync(process.execPath, [lint], { encoding: 'utf8' });
  assert.equal(res.status, 0, `R14 boundary lint failed:\n${res.stdout}${res.stderr}`);
});
