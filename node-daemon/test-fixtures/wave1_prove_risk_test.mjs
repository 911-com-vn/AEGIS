import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync, spawnSync } from 'node:child_process';

import {
  runHarnessVerify,
  runHarnessVerifyAsync,
  runRedBeforeGreenAfter,
  runRedBeforeGreenAfterAsync,
  runTamperProofRiskSort,
  runTamperProofRiskSortAsync,
} from '../executors/verify_commands.mjs';

function git(cwd, args) {
  execFileSync('git', args, { cwd, stdio: 'pipe' });
}

function makeTempRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-wave1-repo-'));
  git(dir, ['init', '-b', 'main']);
  git(dir, ['config', 'user.email', 'test@aegis.local']);
  git(dir, ['config', 'user.name', 'AEGIS Test']);
  writeFileSync(join(dir, 'cart.mjs'), 'export function total(price, qty) { return price; }\n');
  mkdirSync(join(dir, 'tests'), { recursive: true });
  writeFileSync(join(dir, 'tests', 'existing.test.mjs'), 'import assert from "node:assert/strict";\nimport { total } from "../cart.mjs";\nassert.equal(total(10, 1), 10);\n');
  git(dir, ['add', '.']);
  git(dir, ['commit', '-m', 'base buggy cart']);
  git(dir, ['checkout', '-b', 'feature/fix-cart']);
  return dir;
}

test('runRedBeforeGreenAfter refuses lazy test that passes on base', () => {
  const dir = makeTempRepo();
  try {
    // Lazy test: tests qty=1 which already passed on base!
    writeFileSync(join(dir, 'tests', 'cart.test.mjs'), 'import assert from "node:assert/strict";\nimport { total } from "../cart.mjs";\nassert.equal(total(5, 1), 5);\n');
    const res = runRedBeforeGreenAfter({
      cwd: dir,
      testCmd: 'node tests/cart.test.mjs',
      testFiles: ['tests/cart.test.mjs'],
      baseRef: 'main',
    });
    assert.equal(res.red_before_ok, false);
    assert.equal(res.reason, 'lazy_test_passed_on_base');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('runRedBeforeGreenAfter proves genuine fix (red on base, green on HEAD)', () => {
  const dir = makeTempRepo();
  try {
    writeFileSync(join(dir, 'cart.mjs'), 'export function total(price, qty) { return price * qty; }\n');
    writeFileSync(join(dir, 'tests', 'cart.test.mjs'), 'import assert from "node:assert/strict";\nimport { total } from "../cart.mjs";\nassert.equal(total(10, 3), 30);\n');
    const res = runHarnessVerify({
      cwd: dir,
      verifySpec: {
        base_ref: 'main',
        prove_red_green: true,
        prove_test_command: 'node tests/cart.test.mjs',
        prove_test_files: ['tests/cart.test.mjs'],
        commands: ['node tests/existing.test.mjs'],
      },
    });
    assert.equal(res.passed, true);
    assert.equal(res.red_before_ok, true);
    assert.equal(res.green_after_ok, true);
    assert.equal(res.suite_ok, true);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('factory/risk.py flags deleted test lines and >400 lines as high, docs as low', () => {
  const pyBin = process.platform === 'win32' ? 'python' : 'python3';
  const scriptPath = join(process.cwd(), 'factory', 'risk.py');

  const delTests = spawnSync(pyBin, [scriptPath, '--stdin-numstat'], {
    input: '5\t3\tinternal/factory/workitem/verify_gate_test.go\n',
    encoding: 'utf8',
  });
  assert.equal(delTests.status, 0);
  const parsedHigh = JSON.parse(delTests.stdout);
  assert.equal(parsedHigh.risk_level, 'high');
  assert.equal(parsedHigh.deleted_test_lines, 3);

  const docsOnly = spawnSync(pyBin, [scriptPath, '--stdin-numstat'], {
    input: '12\t2\tdocs/README.md\n',
    encoding: 'utf8',
  });
  assert.equal(docsOnly.status, 0);
  const parsedLow = JSON.parse(docsOnly.stdout);
  assert.equal(parsedLow.risk_level, 'low');
});

test('runTamperProofRiskSort fails closed to high when risk.py missing on base', () => {
  const dir = makeTempRepo();
  try {
    const res = runTamperProofRiskSort({ cwd: dir, baseRef: 'main', headRef: 'HEAD' });
    assert.equal(res.risk_level, 'high');
    assert.equal(res.shadow_mode, true);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('P0-2: unsafe git refs starting with dash or containing .. are rejected fail-closed', () => {
  const dir = makeTempRepo();
  try {
    const proveRes = runRedBeforeGreenAfter({
      cwd: dir,
      testCmd: 'node tests/existing.test.mjs',
      testFiles: ['tests/existing.test.mjs'],
      baseRef: '--output=/tmp/pwned',
    });
    assert.equal(proveRes.red_before_ok, false);
    assert.equal(proveRes.reason, 'unsafe_base_ref');

    const riskRes = runTamperProofRiskSort({
      cwd: dir,
      baseRef: '--ext-diff',
      headRef: 'HEAD',
    });
    assert.equal(riskRes.risk_level, 'high');
    assert.ok(riskRes.reasons.includes('unsafe_git_ref'));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('runHarnessVerifyAsync proves red-before/green-after without freezing the Node event loop', async () => {
  const dir = makeTempRepo();
  try {
    writeFileSync(join(dir, 'cart.mjs'), 'export function total(price, qty) { return price * qty; }\n');
    writeFileSync(join(dir, 'tests', 'cart.test.mjs'), 'import assert from "node:assert/strict";\nimport { total } from "../cart.mjs";\nassert.equal(total(10, 3), 30);\n');

    let ticks = 0;
    const timer = setInterval(() => { ticks += 1; }, 15);
    try {
      const res = await runHarnessVerifyAsync({
        cwd: dir,
        verifySpec: {
          base_ref: 'main',
          prove_red_green: true,
          prove_test_command: 'node -e "setTimeout(() => {}, 120)" && node tests/cart.test.mjs',
          prove_test_files: ['tests/cart.test.mjs'],
          commands: ['node tests/existing.test.mjs'],
        },
      });
      assert.equal(res.passed, true);
      assert.equal(res.red_before_ok, true);
      assert.equal(res.green_after_ok, true);
      assert.equal(res.suite_ok, true);
      assert.ok(ticks >= 3, `expected event-loop timer ticks during async verify, got ${ticks}`);
    } finally {
      clearInterval(timer);
    }

    const unsafeProve = await runRedBeforeGreenAfterAsync({
      cwd: dir,
      testCmd: 'node tests/existing.test.mjs',
      testFiles: ['tests/existing.test.mjs'],
      baseRef: '--output=/tmp/pwned',
    });
    assert.equal(unsafeProve.red_before_ok, false);
    assert.equal(unsafeProve.reason, 'unsafe_base_ref');

    const unsafeRisk = await runTamperProofRiskSortAsync({
      cwd: dir,
      baseRef: '--ext-diff',
      headRef: 'HEAD',
    });
    assert.equal(unsafeRisk.risk_level, 'high');
    assert.ok(unsafeRisk.reasons.includes('unsafe_git_ref'));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
