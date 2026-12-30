import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, readlinkSync, renameSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { gunzipSync } from 'node:zlib';
import { createChangeExport } from '../change_export.mjs';
import { snapshot } from '../executors/trusted_repo.mjs';
import { runHarnessVerify } from '../executors/verify_commands.mjs';
import { prepareWorkspace } from '../executors/workitem_workspace.mjs';

const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();

let baseRepoDir;
function getBaseRepo() {
  if (!baseRepoDir) {
    baseRepoDir = mkdtempSync(join(tmpdir(), 'aegis-bestof-tpl-'));
    git(baseRepoDir, 'init', '-q');
    writeFileSync(join(baseRepoDir, 'a.txt'), 'start\n');
    git(baseRepoDir, 'add', '-A');
    git(baseRepoDir, 'commit', '-qm', 'init');
    process.once('exit', () => rmSync(baseRepoDir, { recursive: true, force: true }));
  }
  return baseRepoDir;
}

function fixture(t) {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-bestof-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(dirname(repo), { recursive: true });
  cpSync(getBaseRepo(), repo, { recursive: true });
  const prepare = (extra = {}) => prepareWorkspace({ mount: `${join(tmp, 'workspaces')}:/w`, spec: { work_item_id: 'wi_1', repository: 'acme/demo', ...extra } });
  const round = (slot_start, extra = {}) => Promise.all([1, 2, 3].map((i) => prepare({ branch_slot: `attempt-${i}`, slot_start, ...extra })));
  return { prepare, round, dir: join(tmp, '.aegis-workitems-workspaces', 'wi_1') };
}

const text = (ws, name = 'a.txt') => readFileSync(join(ws.dir, name), 'utf8');
const verify = (ws) => runHarnessVerify({ repo: ws.harness, dir: ws.dir, spec: { max_added_lines: 1e6 }, image: 'none', tmp: dirname(ws.harness) });
const won = (n, id = 'stgr_A') => ({ promote: { slot: `attempt-${n}`, id } });

test('the stage after bestOf works on the winner\'s files, and keeps its own later changes', { concurrency: true }, async (t) => {
  const { prepare, round, dir } = fixture(t);
  const main = await prepare(); // an earlier stage
  writeFileSync(join(main.dir, 'spec.md'), 'the plan\n');
  const attempts = await round('implement:');
  for (const [i, ws] of attempts.entries()) {
    assert.equal(ws.error, undefined);
    assert.equal(text(ws, 'spec.md'), 'the plan\n', 'an attempt sees what earlier stages did');
    writeFileSync(join(ws.dir, 'a.txt'), `try ${i + 1}\n`);
  }
  const checked = await verify(attempts[1]);

  const next = await prepare(won(2));
  assert.deepEqual([next.error, next.dir, next.harness], [undefined, main.dir, main.harness]);
  assert.equal(text(next), 'try 2\n');
  assert.deepEqual(readdirSync(dir).sort(), ['demo', 'demo.harness.git'], 'nothing else is left');
  // The harness repository came along: same start, same verified commit.
  const snap = await snapshot({ repo: next.harness, dir: next.dir });
  assert.deepEqual([snap.base, snap.tree], [checked.base_sha, checked.tree_sha]);
  assert.deepEqual(snap.files.map((f) => f.path), ['a.txt', 'spec.md']);

  writeFileSync(join(next.dir, 'a.txt'), 'reviewed\n');
  const again = await prepare(won(2));
  assert.equal(text(again), 'reviewed\n', 'the promotion is done once');
});

test('a revision starts every attempt from the winner, and the next winner replaces it', { concurrency: true }, async (t) => {
  const { prepare, round } = fixture(t);
  const first = await round('implement:');
  first.forEach((ws, i) => writeFileSync(join(ws.dir, 'a.txt'), `try ${i + 1}\n`));
  const linkPath = join(first[2].dir, 'link');
  symlinkSync('/etc/hostname', linkPath);
  const expectedTarget = readlinkSync(linkPath);

  // No stage in between, and all three arrive at once.
  const second = await round('implement:stgr_A', won(3));
  assert.deepEqual(second.map((ws) => ws.error ?? text(ws)), ['try 3\n', 'try 3\n', 'try 3\n']);
  assert.equal(readlinkSync(join(second[0].dir, 'link')), expectedTarget, 'a link is copied, not followed');
  writeFileSync(join(second[0].dir, 'a.txt'), 'second round\n');
  const repeated = await prepare({ branch_slot: 'attempt-1', slot_start: 'implement:stgr_A', ...won(3) });
  assert.equal(text(repeated), 'second round\n', 'the same round goes on where it was');

  assert.equal(text(await prepare(won(1, 'stgr_B'))), 'second round\n');
  // A late copy of an older dispatch changes nothing.
  assert.equal(text(await prepare(won(3))), 'second round\n');
});

test('attempts without a winner go on, until the main checkout has moved', { concurrency: true }, async (t) => {
  const { prepare, round } = fixture(t);
  const [one] = await round('implement:');
  writeFileSync(join(one.dir, 'a.txt'), 'half done\n');
  assert.equal(text((await round('implement:'))[0]), 'half done\n');
  writeFileSync(join((await prepare()).dir, 'a.txt'), 'repaired by hand\n');
  assert.deepEqual((await round('implement:stgr_FIX')).map((ws) => text(ws)), Array(3).fill('repaired by hand\n'));
});

test('a promotion that was cut off is finished by the next run', { concurrency: true }, async (t) => {
  const steps = [
    ['before anything moved', () => {}],
    ['main taken away', (dir) => rmSync(join(dir, 'demo'), { recursive: true })],
    ['no main at all', (dir) => ['demo', 'demo.harness.git'].forEach((n) => rmSync(join(dir, n), { recursive: true }))],
    ['only the harness repository moved', (dir) => {
      ['demo', 'demo.harness.git'].forEach((n) => rmSync(join(dir, n), { recursive: true }));
      renameSync(join(dir, 'attempt-2', 'demo.harness.git'), join(dir, 'demo.harness.git'));
    }],
  ];
  await Promise.all(steps.map(async ([what, cut]) => {
    const { prepare, round, dir } = fixture(t);
    await prepare();
    const attempts = await round('implement:');
    attempts.forEach((ws, i) => writeFileSync(join(ws.dir, 'a.txt'), `try ${i + 1}\n`));
    const { tree_sha } = await verify(attempts[1]);
    writeFileSync(join(attempts[1].harness, 'aegis-promoted'), 'stgr_A'); // the first step
    cut(dir);
    const next = await prepare(won(2));
    assert.equal(next.error, undefined, what);
    assert.equal((await snapshot({ repo: next.harness, dir: next.dir })).tree, tree_sha, what);
  }));
});

test('a winner that is not on the node fails the stage instead of losing the change', { concurrency: true }, async (t) => {
  const { prepare } = fixture(t);
  const main = await prepare();
  assert.match((await prepare(won(1))).error, /^workspace_promote_failed: .*attempt-1/);
  assert.match((await prepare({ promote: { slot: '../x', id: 'stgr_A' } })).error, /^workspace_promote_failed/);
  assert.ok(existsSync(main.dir), 'what was there is kept');
  // A foreman turn reads only, and may be on another node.
  assert.equal((await prepare({ promote: { slot: 'attempt-1', id: 'stgr_A', optional: true } })).error, undefined);
});

test('the winner\'s change can be published before it was promoted, and after', { concurrency: true }, async (t) => {
  const { prepare, round, dir } = fixture(t);
  await prepare();
  const attempts = await round('implement:');
  attempts.forEach((ws, i) => writeFileSync(join(ws.dir, 'a.txt'), `try ${i + 1}\n`));
  const checked = [];
  for (const ws of attempts) checked.push(await verify(ws));
  for (const step of ['before', 'after']) {
    const got = await createChangeExport({ baseDir: () => dirname(dir) })({ work_item_id: 'wi_1', repository: 'acme/demo', commit: checked[1].commit_sha });
    assert.equal(got.error, undefined, step);
    const change = JSON.parse(gunzipSync(Buffer.from(got.data, 'base64')));
    assert.equal(Buffer.from(change.files[0].content, 'base64').toString(), 'try 2\n');
    await prepare(won(2));
  }
});
