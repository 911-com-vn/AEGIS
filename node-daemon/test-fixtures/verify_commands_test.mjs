import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import {
  buildCleanVerifyEnv,
  globToRegExp,
  matchForbiddenPaths,
  parseNumstat,
  runHarnessVerify,
} from '../executors/verify_commands.mjs';

function initTempGitRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-verify-test-'));
  execFileSync('git', ['init', '--quiet'], { cwd: dir });
  execFileSync('git', ['config', 'user.email', 'test@aegis.local'], { cwd: dir });
  execFileSync('git', ['config', 'user.name', 'AEGIS Test'], { cwd: dir });
  mkdirSync(join(dir, 'src'), { recursive: true });
  mkdirSync(join(dir, 'db', 'migrations'), { recursive: true });
  const bigLines = Array.from({ length: 500 }, (_, i) => `export const dead_${i} = ${i};`).join('\n') + '\n';
  writeFileSync(join(dir, 'src', 'app.js'), bigLines, 'utf8');
  writeFileSync(join(dir, 'db', 'migrations', '0005_init.sql'), 'CREATE TABLE x (id INT);\n', 'utf8');
  execFileSync('git', ['add', '.'], { cwd: dir });
  execFileSync('git', ['commit', '--quiet', '-m', 'init'], { cwd: dir });
  return dir;
}

test('buildCleanVerifyEnv strips provider keys and tokens', () => {
  const clean = buildCleanVerifyEnv({
    PATH: '/usr/bin',
    OPENAI_API_KEY: 'sk-secret',
    ANTHROPIC_API_KEY: 'sk-ant-secret',
    GH_TOKEN: 'ghp_secret',
    AEGIS_WORKLOAD_TOKEN: 'tok_secret',
    LANG: 'en_US.UTF-8',
  });
  assert.equal(clean.PATH, '/usr/bin');
  assert.equal(clean.HOME, '/tmp');
  assert.equal(clean.OPENAI_API_KEY, undefined);
  assert.equal(clean.ANTHROPIC_API_KEY, undefined);
  assert.equal(clean.GH_TOKEN, undefined);
  assert.equal(clean.AEGIS_WORKLOAD_TOKEN, undefined);
});

test('globToRegExp and matchForbiddenPaths reject traversal and match nested paths', () => {
  assert.equal(globToRegExp('../secrets'), null);
  assert.equal(globToRegExp('/etc/passwd'), null);
  const hits = matchForbiddenPaths(
    ['src/app.js', 'db/migrations/0043_new.sql', 'infra/k8s/deploy.yaml', '.env.local'],
    ['db/migrations/**', 'infra/**', '.env*'],
  );
  assert.deepEqual(hits, ['.env.local', 'db/migrations/0043_new.sql', 'infra/k8s/deploy.yaml']);
});

test('parseNumstat sums insertions/deletions and tolerates binary entries', () => {
  const out = parseNumstat('12\t3\tsrc/a.ts\n-\t-\tassets/logo.png\n5\t200\tsrc/b.ts\n');
  assert.equal(out.diffAdded, 17);
  assert.equal(out.diffDeleted, 203);
  assert.deepEqual(out.files, ['src/a.ts', 'assets/logo.png', 'src/b.ts']);
});

test('runHarnessVerify checks insertions (not deletions) so dead-code cleanup passes', () => {
  const dir = initTempGitRepo();
  try {
    // Delete 500 lines of dead code, add only 3 clean lines.
    writeFileSync(join(dir, 'src', 'app.js'), 'export const alive = 1;\nexport const two = 2;\nexport const three = 3;\n', 'utf8');
    const res = runHarnessVerify({
      cwd: dir,
      verifySpec: {
        commands: ['node -e "process.exit(0)"'],
        max_added_lines: 20,
        forbidden_paths: ['db/migrations/**'],
      },
      env: { ...process.env, OPENAI_API_KEY: 'must-not-leak' },
    });
    assert.equal(res.passed, true);
    assert.equal(res.exit_code, 0);
    assert.equal(res.diff_added, 3);
    assert.equal(res.diff_deleted, 500);
    assert.equal(res.diff_ok, true);
    assert.equal(res.forbidden_ok, true);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('runHarnessVerify fails on insertions cap, forbidden untracked file, or failing command', () => {
  const dir = initTempGitRepo();
  try {
    // 1. Exceed max_added_lines via untracked file AND touch forbidden path.
    writeFileSync(join(dir, 'src', 'new_big.js'), Array.from({ length: 30 }, (_, i) => `const a${i} = ${i};`).join('\n') + '\n', 'utf8');
    writeFileSync(join(dir, 'db', 'migrations', '0005_init.sql'), 'ALTER TABLE x ADD COLUMN y INT;\n', 'utf8');
    const res = runHarnessVerify({
      cwd: dir,
      verifySpec: {
        commands: ['node -e "if (process.env.OPENAI_API_KEY) process.exit(9); process.exit(0)"'],
        max_added_lines: 10,
        forbidden_paths: ['db/migrations/**'],
      },
      env: { ...process.env, OPENAI_API_KEY: 'secret-key' },
    });
    assert.equal(res.exit_code, 0); // clean env verified: OPENAI_API_KEY was NOT visible!
    assert.equal(res.diff_ok, false);
    assert.ok(res.diff_added >= 30);
    assert.equal(res.forbidden_ok, false);
    assert.deepEqual(res.forbidden_touched, ['db/migrations/0005_init.sql']);
    assert.equal(res.passed, false);

    // 2. Failing verify command reports non-zero exit_code + output_tail.
    const resFail = runHarnessVerify({
      cwd: dir,
      verifySpec: {
        commands: ['node -e "console.error(\'boom-test-failure\'); process.exit(2)"'],
      },
    });
    assert.equal(resFail.passed, false);
    assert.equal(resFail.exit_code, 2);
    assert.match(resFail.output_tail, /boom-test-failure/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
