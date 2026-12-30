// scripts/ci-plan.sh decides which CI jobs run. A wrong "false" hides a bug.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';

const script = resolve(import.meta.dirname, '../../scripts/ci-plan.sh');
const ALL = { fast: 'true', code: 'true', backend: 'true', e2e: 'true', container: 'true' };
const NONE = { fast: 'false', code: 'false', backend: 'false', e2e: 'false', container: 'false' };

function repo(t) {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-plan-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const git = (...a) => execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', '-c', 'commit.gpgsign=false', ...a], { cwd: dir, encoding: 'utf8' }).trim();
  const write = (f, text) => { mkdirSync(dirname(join(dir, f)), { recursive: true }); writeFileSync(join(dir, f), text); };
  const plan = (event, env = {}) => Object.fromEntries(
    execFileSync('bash', [script, event], { cwd: dir, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'], env: { ...process.env, ...env } })
      .trim().split('\n').map((l) => l.split('=')));
  git('init', '-q');
  write('node-daemon/moved.mjs', 'the same content, moved\n');
  write('base', '1');
  git('add', '-A');
  git('commit', '-qm', 'base');
  return { dir, git, write, plan };
}

test('a pull request runs the jobs that its files need', (t) => {
  const { git, write, plan } = repo(t);
  for (const [files, code, backend, e2e, container] of [
    [['docs/a.md', 'README.md'], false, false, false, false],
    [['admin-console/src/a.tsx', 'docs/a.md'], true, false, false, false],
    [['internal/a.go'], true, true, false, false],
    [['internal/console/README.md'], true, true, false, false],
    [['docs/a.md', 'db/migrations/0099_a.sql'], true, true, true, false],
    [['node-daemon/daemon.mjs'], true, true, true, true],
    [['docker/Dockerfile.aegis-worker'], true, true, false, true],
    [['.github/workflows/ci.yml'], true, true, true, true],
    [['tests/integration/no_root_user_test.mjs'], true, true, false, true],
    [['a-new-directory/x'], true, true, false, false],
  ]) {
    for (const f of files) write(f, String(Math.random()));
    git('add', '-A');
    git('commit', '-qm', 'change');
    const want = { fast: 'true', code: `${code}`, backend: `${backend}`, e2e: `${e2e}`, container: `${container}` };
    assert.deepEqual(plan('pull_request'), want, files.join(' '));
  }
  git('mv', 'node-daemon/moved.mjs', 'docs/moved.mjs');
  git('commit', '-qm', 'move');
  assert.deepEqual(plan('pull_request'), ALL, 'moving a file away counts as changing it');
});

test('without a commit to compare with, everything runs', (t) => {
  assert.deepEqual(repo(t).plan('pull_request'), ALL);
});

test('main is tested again unless its exact content passed in the pull request', (t) => {
  const { dir, git, plan } = repo(t);
  const tree = git('rev-parse', 'HEAD^{tree}');
  // Stands in for GitHub: pulls, the tree of the PR head, the passed runs.
  mkdirSync(join(dir, 'bin'));
  writeFileSync(join(dir, 'bin/gh'), `#!/bin/sh
[ -z "$FAIL" ] || exit 1
case "$2" in
  */pulls) echo "$HEAD_SHA" ;;
  */git/commits/abc) echo "$TREE" ;;
  */runs*head_sha=abc*) echo "$PASSED" ;;
  *) exit 1 ;;
esac
`, { mode: 0o755 });
  const env = { PATH: `${join(dir, 'bin')}:${process.env.PATH}`, GITHUB_REPOSITORY: 'o/r', HEAD_SHA: 'abc', TREE: tree, PASSED: '1' };
  assert.deepEqual(plan('push', env), NONE);
  assert.deepEqual(plan('push', { ...env, TREE: 'other' }), ALL, 'main had moved on');
  assert.deepEqual(plan('push', { ...env, PASSED: '0' }), ALL, 'CI did not pass');
  assert.deepEqual(plan('push', { ...env, HEAD_SHA: '' }), ALL, 'not from a pull request');
  assert.deepEqual(plan('push', { ...env, FAIL: '1' }), ALL, 'GitHub does not answer');
});
