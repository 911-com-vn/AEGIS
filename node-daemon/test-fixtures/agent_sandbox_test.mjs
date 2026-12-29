import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, writeFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { sandboxed, exitStatus } from '../agent_sandbox.mjs';

const home = () => {
  const dir = mkdtempSync(join(tmpdir(), 'sbx-home-'));
  mkdirSync(join(dir, '.sessions', 'hooks'), { recursive: true });
  mkdirSync(join(dir, '.claude'));
  writeFileSync(join(dir, '.claude.json'), '{}');
  return dir;
};
const values = (args, flag) => args.flatMap((a, i) => (a === flag ? [args[i + 1]] : []));

test('off unless the node asks for it', () => {
  for (const env of [{}, { AEGIS_AGENT_LANDLOCK: '0' }]) {
    assert.deepEqual(sandboxed('claude', ['-p', 'hi'], '/w', env), { command: 'claude', args: ['-p', 'hi'] });
  }
});

test('the home directory is readable except the shared sessions volume', () => {
  const dir = home();
  const hooks = join(dir, '.sessions', 'hooks', 'run_1.a1.ndjson');
  const { command, args } = sandboxed('claude', ['-p', '--', 'x'], '/w',
    { AEGIS_AGENT_LANDLOCK: '1', AEGIS_HOOK_EVENTS: hooks }, { home: dir });
  assert.equal(command, 'aegis-runner');
  assert.deepEqual(args.slice(-4), ['claude', '-p', '--', 'x']);
  assert.equal(args[args.length - 5], '--');
  assert.ok(args.includes('-landlock') && args.includes('-inherit-env'));
  assert.deepEqual(values(args, '-cwd'), ['/w']);
  assert.deepEqual(values(args, '-mode'), ['stdio']);
  assert.deepEqual(values(args, '-ro').filter((p) => p.startsWith(dir)), [join(dir, '.claude')]);
  assert.deepEqual(values(args, '-ro-file'), [join(dir, '.claude.json')]);
  // Of the sessions volume, only this attempt's own hook feed, made beforehand
  // so that a rule can name it.
  assert.deepEqual(values(args, '-rw-file'), [hooks]);
  assert.ok(existsSync(hooks));
  assert.ok(!values(args, '-ro').some((p) => p.includes('.sessions')));
});

test('without a hook feed nothing of the sessions volume is granted', () => {
  const { args } = sandboxed('codex', [], '/w', { AEGIS_AGENT_LANDLOCK: '1' }, { home: home() });
  assert.ok(!args.some((a) => a.includes('.sessions')));
});

test('a runner that cannot confine the job is not reported as a docker failure', () => {
  assert.equal(exitStatus(125, { AEGIS_AGENT_LANDLOCK: '1' }), 78);
  assert.equal(exitStatus(125, {}), 125);
  assert.equal(exitStatus(1, { AEGIS_AGENT_LANDLOCK: '1' }), 1);
});
