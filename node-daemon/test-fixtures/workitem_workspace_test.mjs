import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { parseMount, prepareWorkspace, withoutCredentials } from '../executors/workitem_workspace.mjs';
import { snapshot } from '../executors/trusted_repo.mjs';
import { runSetupCommands } from '../executors/setup_commands.mjs';

const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();

function fixture(t) {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-ws-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const root = join(tmp, 'workspaces');
  const repo = join(root, 'acme', 'demo');
  mkdirSync(repo, { recursive: true });
  git(repo, 'init', '-q');
  writeFileSync(join(repo, 'a.txt'), 'one\n');
  git(repo, 'add', 'a.txt');
  git(repo, 'commit', '-qm', 'one');
  const first = git(repo, 'rev-parse', 'HEAD');
  writeFileSync(join(repo, 'a.txt'), 'two\n');
  git(repo, 'commit', '-qam', 'two');
  git(repo, 'remote', 'add', 'origin', 'https://someone:s3cret@github.com/acme/demo.git');
  return { tmp, repo, first, mount: `${root}:/app/workspaces` };
}

const spec = (id, extra = {}) => ({ work_item_id: id, repository: 'acme/demo', ...extra });

test('each work item gets its own clone, reused by its later runs', async (t) => {
  const { repo, mount } = fixture(t);
  const one = await prepareWorkspace({ mount, spec: spec('wi_1') });
  writeFileSync(join(one.dir, 'a.txt'), 'changed by wi_1\n');
  const again = await prepareWorkspace({ mount, spec: spec('wi_1') });
  const two = await prepareWorkspace({ mount, spec: spec('wi_2') });

  assert.equal(again.dir, one.dir);
  assert.equal(readFileSync(join(again.dir, 'a.txt'), 'utf8'), 'changed by wi_1\n');
  assert.equal(readFileSync(join(two.dir, 'a.txt'), 'utf8'), 'two\n');
  assert.equal(readFileSync(join(repo, 'a.txt'), 'utf8'), 'two\n');
  assert.equal(one.mount, `${one.dir}:/app/workspaces`);
  // Writable by the container's user; the remote carries no password.
  assert.equal(statSync(join(one.dir, 'a.txt')).mode & 0o666, 0o666);
  assert.equal(git(one.dir, 'remote', 'get-url', 'origin'), 'https://github.com/acme/demo.git');
});

test('a ref picks the commit, and one that is not there fails the run', async (t) => {
  const { mount, first } = fixture(t);
  const at = await prepareWorkspace({ mount, spec: spec('wi_1', { ref: first }) });
  assert.equal(readFileSync(join(at.dir, 'a.txt'), 'utf8'), 'one\n');

  const missing = await prepareWorkspace({ mount, spec: spec('wi_2', { ref: '0'.repeat(40) }) });
  assert.match(missing.error, /^workspace_prepare_failed/);
  const again = await prepareWorkspace({ mount, spec: spec('wi_2', { ref: '0'.repeat(40) }) });
  assert.ok(again.error, 'a failed attempt leaves no half made clone behind');
});

test('two runs preparing at once share one clone', async (t) => {
  const { mount } = fixture(t);
  const [a, b] = await Promise.all([1, 2].map(() => prepareWorkspace({ mount, spec: spec('wi_1') })));
  assert.equal(a.error ?? b.error, undefined);
  assert.equal(a.dir, b.dir);
  assert.ok(existsSync(join(a.dir, 'a.txt')));
});

test('a repository that is not on the node is fetched, and never replaced by the shared directory', async (t) => {
  const { tmp, mount, first } = fixture(t);
  assert.equal(await prepareWorkspace({ mount, spec: undefined }), null);
  const hub = join(tmp, 'hub');
  mkdirSync(join(hub, 'acme'), { recursive: true });
  execFileSync('git', ['clone', '-q', '--bare', join(tmp, 'workspaces/acme/demo'), join(hub, 'acme/other.git')], { stdio: 'ignore' });
  process.env.AEGIS_GIT_BASE_URL = `file://${hub}`;
  t.after(() => { delete process.env.AEGIS_GIT_BASE_URL; });
  const other = (id) => prepareWorkspace({ mount, spec: { work_item_id: id, repository: 'acme/other', ref: first } });
  const [a, b] = await Promise.all([other('wi_1'), other('wi_2')]);
  assert.equal(a.error ?? b.error, undefined);
  assert.notEqual(a.dir, b.dir);
  assert.equal(readFileSync(join(a.dir, 'a.txt'), 'utf8'), 'one\n');
  assert.ok(!existsSync(join(tmp, 'workspaces/acme/other')), 'the directory of the person is left alone');

  const gone = await prepareWorkspace({ mount, spec: { work_item_id: 'wi_3', repository: 'acme/gone' } });
  assert.match(gone.error, /^workspace_repository_missing: .*acme\/gone/);
  assert.equal(gone.mount, undefined);
  assert.match((await prepareWorkspace({ mount: `${mount}:ro`, spec: spec('wi_1') })).error, /^workspace_read_only/);
  for (const bad of [spec('../x'), { work_item_id: 'wi_1', repository: '../..' }, { work_item_id: 'wi_1', repository: 'a/b/c' }]) {
    assert.match((await prepareWorkspace({ mount, spec: bad })).error, /^workspace_invalid/);
  }
  assert.deepEqual(parseMount('C:\\work:/app/workspaces:rw'), { src: 'C:\\work', dst: '/app/workspaces', mode: 'rw' });
  assert.equal(withoutCredentials('git@github.com:acme/demo.git'), 'git@github.com:acme/demo.git');
});

test('setup commands run once per clone, without the run credentials', async (t) => {
  const { mount } = fixture(t);
  const { dir } = await prepareWorkspace({ mount, spec: spec('wi_1') });
  const env = { PATH: process.env.PATH, ANTHROPIC_API_KEY: 'k' };
  const commands = ['echo "key=$ANTHROPIC_API_KEY" >> setup.log'];
  assert.equal(runSetupCommands(commands, dir, { env }), '');
  assert.equal(runSetupCommands(commands, dir, { env }), '');
  assert.equal(readFileSync(join(dir, 'setup.log'), 'utf8'), 'key=\n');
});

test('a failed setup command is reported and tried again', async (t) => {
  const { mount } = fixture(t);
  const { dir } = await prepareWorkspace({ mount, spec: spec('wi_1') });
  assert.match(runSetupCommands(['exit 3'], dir), /setup command failed \(3\)/);
  assert.equal(runSetupCommands(['true'], dir), '');
});

test('line endings stay as they are where git converts them, as on Windows', async (t) => {
  const { tmp, mount } = fixture(t);
  const config = join(tmp, 'gitconfig');
  writeFileSync(config, '[core]\n\tautocrlf = true\n\teol = crlf\n');
  const before = process.env.GIT_CONFIG_GLOBAL;
  process.env.GIT_CONFIG_GLOBAL = config;
  t.after(() => { if (before === undefined) delete process.env.GIT_CONFIG_GLOBAL; else process.env.GIT_CONFIG_GLOBAL = before; });
  const ws = await prepareWorkspace({ mount, spec: spec('wi_1') });
  assert.equal(readFileSync(join(ws.dir, 'a.txt'), 'utf8'), 'two\n');
  assert.deepEqual((await snapshot({ repo: ws.harness, dir: ws.dir })).files, [], 'nothing changed yet');
});

test('a directory with the same name but of another owner is not used', async (t) => {
  const { tmp, mount } = fixture(t);
  const hub = join(tmp, 'hub');
  mkdirSync(join(hub, 'acme'), { recursive: true });
  execFileSync('git', ['clone', '-q', '--bare', join(tmp, 'workspaces/acme/demo'), join(hub, 'acme/app.git')], { stdio: 'ignore' });
  const other = join(tmp, 'workspaces/app');
  mkdirSync(other);
  execFileSync('git', ['init', '-q', other]);
  execFileSync('git', ['-C', other, 'remote', 'add', 'origin', 'https://example.invalid/someone/app.git']);
  process.env.AEGIS_GIT_BASE_URL = `file://${hub}`;
  t.after(() => { delete process.env.AEGIS_GIT_BASE_URL; });
  const ws = await prepareWorkspace({ mount, spec: { work_item_id: 'wi_1', repository: 'acme/app' } });
  assert.equal(ws.error, undefined);
  assert.equal(readFileSync(join(ws.dir, 'a.txt'), 'utf8'), 'two\n');
});
