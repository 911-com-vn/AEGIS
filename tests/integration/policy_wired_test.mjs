// tests/integration/policy_wired_test.mjs
//
// R13: the declarative permission policy (arch 10.5) must stay WIRED. The
// module shipped with 16 callers - all tests - and gated nothing at runtime
// (found 2026-09-14). This test makes "declared but not deployed" fail the
// build: the policy must keep at least one non-test production caller, and
// the shipped sample policy must stay parseable with known decisions only.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const REPO = join(here, '..', '..');

test('R13: PolicyConfig.Evaluate has at least one non-test production caller', () => {
  let out = '';
  try {
    out = execFileSync('grep', ['-rn', '--include=*.go', '--exclude=*_test.go', '--', '.Evaluate(', join(REPO, 'internal'), join(REPO, 'cmd')], { encoding: 'utf8' });
  } catch (err) {
    // grep exits 1 when nothing matches: that is exactly the regression.
    assert.fail('no non-test production caller of PolicyConfig.Evaluate found - the policy went unwired again');
  }
  const lines = out.trim().split('\n').filter((l) => l.includes('.Evaluate('));
  assert.ok(lines.length >= 1, 'expected >= 1 production caller, got ' + lines.length);
  assert.ok(
    lines.some((l) => l.includes('internal/router/policy_gate.go')),
    'expected the MCP dispatch gate (internal/router/policy_gate.go) to call Evaluate; callers: ' + lines.join(' | '),
  );
});

test('R13: the shipped sample policy stays parseable with known decisions', () => {
  const p = join(REPO, 'deploy', 'aegis_permissions.yaml');
  assert.ok(existsSync(p), p + ' missing');
  const text = readFileSync(p, 'utf8');
  assert.match(text, /^rules:/m);
  const decisions = [...text.matchAll(/decision:\s*(\S+)/g)].map((m) => m[1]);
  assert.ok(decisions.length >= 1, 'sample policy must declare at least one rule');
  for (const d of decisions) {
    assert.ok(['allow', 'ask', 'deny'].includes(d), 'unknown decision in sample policy: ' + d);
  }
});
