import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { appendWorkStep, readWorkSteps, scopedSessionKey, WORK_STEPS_SCHEMA } from '../work_steps.mjs';

test('work_steps isolates sessions by sha256(aegisSessionId)', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-steps-'));
  try {
    assert.notEqual(scopedSessionKey('sess_a'), scopedSessionKey('sess_b'));
    assert.match(scopedSessionKey('sess_a'), /^[0-9a-f]{64}$/);

    appendWorkStep({ baseDir: dir, aegisSessionId: 'sess_a', engine: 'claude', turnId: 't1', kind: 'cmd', summary: 'go test' });
    appendWorkStep({ baseDir: dir, aegisSessionId: 'sess_b', engine: 'opencode', turnId: 't1', kind: 'diff', summary: 'edited main.go' });

    const a = readWorkSteps(dir, 'sess_a');
    const b = readWorkSteps(dir, 'sess_b');
    assert.equal(a.length, 1);
    assert.equal(b.length, 1);
    assert.equal(a[0].schema, WORK_STEPS_SCHEMA);
    assert.equal(a[0].engine, 'claude');
    assert.equal(b[0].engine, 'opencode');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
