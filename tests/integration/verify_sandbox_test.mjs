// The verification sandbox with a real container (needs Docker and the worker
// image). The change under test comes from an agent, so it is treated as hostile.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { runHarnessVerify } from '../../node-daemon/executors/verify_commands.mjs';
import { prepareWorkspace } from '../../node-daemon/executors/workitem_workspace.mjs';

const image = process.env.AEGIS_WORKER_IMAGE || 'company/aegis-worker:v2.0';
const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();

test('the sandbox proves a fix and gives hostile code nothing', { timeout: 120_000 }, async (t) => {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-sandbox-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(join(repo, 'tests'), { recursive: true });
  writeFileSync(join(repo, 'sum.mjs'), 'export const sum = (a, b) => a - b;\n');
  git(repo, 'init', '-q');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'init');
  const secret = join(tmp, 'host-secret');
  writeFileSync(secret, 'x');

  const ws = await prepareWorkspace({ mount: `${join(tmp, 'workspaces')}:/app/workspaces`, spec: { work_item_id: 'wi_1', repository: 'acme/demo' } });
  assert.equal(ws.error, undefined);
  const verify = (spec) => runHarnessVerify({ repo: ws.harness, dir: ws.dir, spec, image, tmp: dirname(ws.harness) });

  writeFileSync(join(ws.dir, 'sum.mjs'), 'export const sum = (a, b) => a + b;\n');
  mkdirSync(join(ws.dir, 'tests'));
  writeFileSync(join(ws.dir, 'tests', 'sum.test.mjs'), `import { sum } from '../sum.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, writeFileSync } from 'node:fs';
import { networkInterfaces } from 'node:os';
test('sum', () => assert.equal(sum(2, 2), 4));
test('nothing to steal', async () => {
  assert.equal(existsSync(${JSON.stringify(secret)}), false);
  assert.equal(existsSync('/var/run/docker.sock'), false);
  assert.deepEqual(Object.keys(networkInterfaces()).filter((n) => n !== 'lo'), []);
  await assert.rejects(fetch('http://1.1.1.1', { signal: AbortSignal.timeout(3000) }));
  assert.equal(process.getuid(), 10001);
  assert.throws(() => writeFileSync('/etc/x', ''));
  assert.deepEqual(Object.keys(process.env).filter((k) => /KEY|SECRET|PASSWORD|_TOKEN/.test(k)), []);
});
`);
  // Files as a container makes them: another user's, some of them private.
  execFileSync('docker', ['run', '--rm', '--user=10001:10001', `-v=${ws.dir}:/w`, '-w=/w', image, 'sh', '-c',
    'umask 077; mkdir private; echo x > private/file; echo y > top']);
  const command = 'node --test tests/sum.test.mjs';
  const good = await verify({ prove_red_green: true, prove_test_command: command, commands: [command] });
  assert.equal(good.passed, true, good.output_tail);
  assert.ok(good.before_exit_code > 0);
  assert.equal(good.files_changed, 4);

  // What the suite leaves behind belongs to the container's user.
  const slow = await verify({ commands: ['mkdir -p a/b && touch a/b/c && chmod 700 a && sleep 60'], timeout_sec: 10 });
  assert.equal(slow.exit_code, 124);
  assert.deepEqual(readdirSync(dirname(ws.harness)).sort(), ['demo', 'demo.harness.git']);
  assert.equal(execFileSync('docker', ['ps', '-q', '--filter', 'name=aegis-verify-'], { encoding: 'utf8' }), '');
  assert.ok(existsSync(secret));
});
