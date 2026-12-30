import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';

const exitOf = (t, script) => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-exit-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, 'agy'), `#!/bin/sh\n${script}\n`);
  chmodSync(join(dir, 'agy'), 0o755);
  return spawnSync(process.execPath, [join(import.meta.dirname, '../agent-run.mjs')], {
    env: { PATH: dir + delimiter + process.env.PATH, HOME: dir, AEGIS_ENGINE: 'agy', AEGIS_PROMPT: 'hi', AEGIS_WORKDIR: dir },
  }).status;
};

const isWin = process.platform === 'win32';

test('an agent that is killed does not look successful', { skip: isWin && 'POSIX #!/bin/sh kill semantics' }, (t) => {
  assert.equal(exitOf(t, 'kill -KILL $$'), 137);
  assert.equal(exitOf(t, 'kill -TERM $$'), 143);
});

test('an exit code is passed on', { skip: isWin && 'POSIX #!/bin/sh shim not executable on Windows' }, (t) => {
  assert.equal(exitOf(t, 'exit 0'), 0);
  assert.equal(exitOf(t, 'exit 3'), 3);
});
