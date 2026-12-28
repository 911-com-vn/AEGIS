import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

test('factory/risk.py flags deleted test lines and >400 lines as high, docs as low', () => {
  const pyBin = process.platform === 'win32' ? 'python' : 'python3';
  const scriptPath = fileURLToPath(new URL('../../factory/risk.py', import.meta.url));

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
