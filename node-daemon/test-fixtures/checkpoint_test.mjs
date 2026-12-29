// The checkpoint of a work item: made on one node, restored on another, and
// refused when it is anything else than what a harness makes (AG-13).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, unlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { gunzipSync, gzipSync } from 'node:zlib';
import { createChangeExport } from '../change_export.mjs';
import { fetchCheckpoint, keepCheckpoint, MAX_PACKED, packCheckpoint, readCheckpoint } from '../checkpoint.mjs';
import { removeRunContainers } from '../container.mjs';
import { dropWorkItem, prepareWorkspace, workItemsDir } from '../executors/workitem_workspace.mjs';
import { getBase, snapshot, trustedGit } from '../executors/trusted_repo.mjs';
import { createStopHandler } from '../node_stop.mjs';
import { createRunCancelRegistry } from '../run_cancel.mjs';
import { createSecretScrubber } from '../secret_scrub.mjs';

const git = (dir, ...args) => execFileSync('git', ['-C', dir, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8', stdio: 'pipe' }).trim();
const sha256 = (b) => createHash('sha256').update(b).digest('hex');
const stay = (s) => s;
const spec = { work_item_id: 'wi_1', repository: 'acme/app' };

/** Two nodes with a checkout of the same repository each. */
function twoNodes(t) {
  const top = mkdtempSync(join(tmpdir(), 'aegis-checkpoint-'));
  t.after(() => rmSync(top, { recursive: true, force: true }));
  const src = join(top, 'src');
  mkdirSync(join(src, 'sub'), { recursive: true });
  for (const [p, text] of [['a.txt', 'one\n'], ['gone.txt', 'x\n'], ['sub/b.txt', 'b\n'], ['.gitignore', 'node_modules/\n.env\n']]) writeFileSync(join(src, p), text);
  symlinkSync('/etc', join(src, 'etc'));
  git(src, 'init', '-q');
  git(src, 'add', '-A');
  git(src, 'commit', '-qm', 'one');
  const mount = (node) => {
    const root = join(top, node, 'ws');
    mkdirSync(join(root, 'acme'), { recursive: true });
    git(src, 'clone', '-q', src, join(root, 'acme', 'app'));
    return `${root}:/app/workspaces`;
  };
  return { src, a: mount('a'), b: mount('b') };
}

/** What the gateway does between two nodes. */
async function handOver(ws, stageRun = 'stgr_1') {
  const kept = await keepCheckpoint({ repo: ws.harness, scrub: stay, snapshot: () => snapshot({ repo: ws.harness, dir: ws.dir }) });
  const data = await packCheckpoint(ws.harness, kept.commit_sha);
  return { data, checkpoint: { ...kept, sha256: sha256(data), stage_run_id: stageRun } };
}

test('another node goes on with the files of the first, on a clean repository', async (t) => {
  const { a, b, src } = twoNodes(t);
  const ws = await prepareWorkspace({ mount: a, spec });
  writeFileSync(join(ws.dir, 'a.txt'), 'two\n');
  unlinkSync(join(ws.dir, 'gone.txt'));
  rmSync(join(ws.dir, 'sub'), { recursive: true });
  writeFileSync(join(ws.dir, 'sub'), 'a file now\n');
  mkdirSync(join(ws.dir, 'bin'));
  writeFileSync(join(ws.dir, 'bin/run'), '#!/bin/sh\n', { mode: 0o755 });
  writeFileSync(join(ws.dir, '.env'), 'IGNORED=1\n');
  writeFileSync(join(ws.dir, '.gitattributes'), '*.txt filter=evil\n');
  git(ws.dir, 'config', 'filter.evil.smudge', 'touch /tmp/never');
  writeFileSync(join(ws.dir, '.git/hooks/pre-commit'), 'never\n');
  const { data, checkpoint } = await handOver(ws);
  assert.deepEqual(await handOver(ws).then((x) => x.checkpoint), checkpoint, 'the same files make the same archive');

  // The repository has moved on: the work goes on from where it started.
  writeFileSync(join(src, 'newer.txt'), 'x\n');
  git(src, 'add', '-A');
  git(src, 'commit', '-qm', 'two');
  const asked = [];
  const next = await prepareWorkspace({ mount: b, spec, placement: { generation: 2, checkpoint }, fetchCheckpoint: async (sha) => { asked.push(sha); return data; } });
  assert.equal(next.error, undefined);
  assert.match(next.note, /restored from the checkpoint of stgr_1/);
  assert.deepEqual(asked, [checkpoint.sha256]);
  const read = (p) => readFileSync(join(next.dir, p), 'utf8');
  assert.deepEqual([read('a.txt'), read('sub'), existsSync(join(next.dir, 'gone.txt')), existsSync(join(next.dir, 'newer.txt')), existsSync(join(next.dir, '.env'))],
    ['two\n', 'a file now\n', false, false, false]);
  assert.ok(lstatSync(join(next.dir, 'bin/run')).mode & 0o100);
  assert.ok(!existsSync(join(next.dir, '.git/hooks/pre-commit')));
  assert.doesNotMatch(readFileSync(join(next.dir, '.git/config'), 'utf8'), /evil/);
  assert.equal(git(next.dir, 'rev-parse', 'HEAD'), checkpoint.base_sha, 'the change is not committed, as before');
  assert.equal(await getBase(next.harness), checkpoint.base_sha);
  assert.equal((await snapshot({ repo: next.harness, dir: next.dir })).tree, checkpoint.tree_sha);

  // The next run finds the checkout as it is, and an old dispatch is refused.
  writeFileSync(join(next.dir, 'a.txt'), 'three\n');
  await prepareWorkspace({ mount: b, spec, placement: { generation: 2, checkpoint }, fetchCheckpoint: () => assert.fail('asked again') });
  assert.equal(read('a.txt'), 'three\n');
  assert.match((await prepareWorkspace({ mount: b, spec, placement: { generation: 1 } })).error, /^workspace_moved/);

  // Back on the first node: what it still has is out of date.
  const { data: later, checkpoint: second } = await handOver(next, 'stgr_2');
  const back = await prepareWorkspace({ mount: a, spec, placement: { generation: 3, checkpoint: second }, fetchCheckpoint: async () => later });
  assert.equal(readFileSync(join(back.dir, 'a.txt'), 'utf8'), 'three\n');
  assert.ok(!existsSync(join(back.dir, '.env')));
});

test('without a checkpoint the work is not silently begun again', async (t) => {
  const { b } = twoNodes(t);
  const r = await prepareWorkspace({ mount: b, spec, placement: { generation: 2, missing: 'stage x has no checkpoint' } });
  assert.equal(r.error, 'workspace_restore_failed: stage x has no checkpoint');
  assert.ok(!existsSync(join(workItemsDir({ mount: b }), 'wi_1', 'app')));
});

test('the winner of a bestOf stage is restored from its own checkpoint', async (t) => {
  const { a, b } = twoNodes(t);
  await prepareWorkspace({ mount: a, spec });
  const slot = await prepareWorkspace({ mount: a, spec: { ...spec, branch_slot: 'attempt-2', slot_start: 'x:' } });
  writeFileSync(join(slot.dir, 'a.txt'), 'winner\n');
  const { data, checkpoint } = await handOver(slot, 'stgr_win');
  const promote = { slot: 'attempt-2', id: 'stgr_win' };
  const go = (more) => prepareWorkspace({ mount: b, spec: { ...spec, ...more }, placement: { generation: 2, checkpoint }, fetchCheckpoint: async () => data });
  // The other node was given the item while the attempts were still running.
  await prepareWorkspace({ mount: b, spec, placement: { generation: 2 } });
  assert.equal(readFileSync(join((await go({ promote })).dir, 'a.txt'), 'utf8'), 'winner\n');
  assert.equal((await go({ promote })).note, undefined, 'done once');
  // On its own node nothing is restored: the attempt is there, with all its files.
  writeFileSync(join(slot.dir, '.env'), 'x');
  const own = await prepareWorkspace({ mount: a, spec: { ...spec, promote }, placement: { generation: 1, checkpoint }, fetchCheckpoint: () => assert.fail('not needed') });
  assert.ok(existsSync(join(own.dir, '.env')));
});

test('a file with a credential of the node is not kept', async (t) => {
  const { a } = twoNodes(t);
  const ws = await prepareWorkspace({ mount: a, spec });
  const scrub = createSecretScrubber([{ name: 'API_KEY', value: 'sk-test-0123456789' }]);
  const keep = () => keepCheckpoint({ repo: ws.harness, scrub, snapshot: () => snapshot({ repo: ws.harness, dir: ws.dir }) });
  writeFileSync(join(ws.dir, 'notes.txt'), 'key: sk-test-0123456789\n');
  await assert.rejects(keep(), /credential/);
  assert.equal(await trustedGit(ws.harness, ['for-each-ref', 'refs/aegis/checkpoints']), '');
  writeFileSync(join(ws.dir, 'notes.txt'), 'no key\n');
  symlinkSync('/etc/passwd', join(ws.dir, 'link'));
  await assert.rejects(keep(), /link is a link/);
  unlinkSync(join(ws.dir, 'link'));
  assert.match((await keep()).commit_sha, /^[0-9a-f]{40}$/);
});

test('the gateway gets a checkpoint in parts, also of a stage before the last one', async (t) => {
  const { a } = twoNodes(t);
  const ws = await prepareWorkspace({ mount: a, spec });
  writeFileSync(join(ws.dir, 'big.bin'), createHash('sha512').update('x').digest('hex').repeat(8000) + Math.random());
  writeFileSync(join(ws.dir, 'noise.bin'), Buffer.from(Array.from({ length: 700_000 }, () => Math.random() * 256)));
  const { data, checkpoint } = await handOver(ws);
  writeFileSync(join(ws.dir, 'a.txt'), 'later\n');
  await handOver(ws);
  const answer = createChangeExport({ baseDir: () => workItemsDir({ mount: a }) });
  const ask = { work_item_id: 'wi_1', repository: 'acme/app', commit: checkpoint.commit_sha };
  assert.match((await answer(ask)).error, /not|verif|unknown|fatal/i, 'it did not pass verification, so it is no change to publish');
  const nc = { request: async (_subject, body) => {
    const { offset } = JSON.parse(body);
    const r = await answer({ ...ask, checkpoint: true, offset });
    return { json: () => r };
  } };
  const got = await fetchCheckpoint({ nc, nodeId: 'b', workItemId: 'wi_1', sha256: checkpoint.sha256 });
  assert.ok(got.equals(data));
  assert.match((await answer({ ...ask, checkpoint: true, commit: '0'.repeat(40) })).error, /no checkpoint/);
});

test('a hostile archive is refused and leaves nothing behind', async (t) => {
  const { a, b } = twoNodes(t);
  const ws = await prepareWorkspace({ mount: a, spec });
  writeFileSync(join(ws.dir, 'a.txt'), 'two\n');
  const { data, checkpoint } = await handOver(ws);
  const outside = join(dirname(b.split(':')[0]), 'escaped');
  const itemDir = join(workItemsDir({ mount: b }), 'wi_1');
  const blob = (text) => ({ content: Buffer.from(text).toString('base64'), sha: createHash('sha1').update(`blob ${text.length}\0${text}`).digest('hex') });
  const tampered = (change) => {
    const c = JSON.parse(gunzipSync(data).toString());
    change(c);
    return gzipSync(JSON.stringify(c));
  };
  const file = (path, mode = '100644') => tampered((c) => c.files.push({ path, mode, ...blob('evil') }));
  const cases = {
    'path up': [file('../../../../escaped'), /invalid path/],
    'absolute path': [file(outside), /invalid path/],
    'windows path': [file('..\\escaped'), /invalid path/],
    'a hook': [file('.git/hooks/post-checkout', '100755'), /invalid path/],
    'the configuration': [file('.GIT/config'), /invalid path/],
    'a nested hook': [file('sub/.git/hooks/pre-commit'), /invalid path/],
    // git itself knows the names that other file systems read as .git.
    'a short name': [file('git~1/config'), /./],
    'an ignorable character': [file('.g\u200cit/config'), /./],
    'a link': [file('link', '120000'), /not an ordinary file/],
    'a nested repository': [file('mod', '160000'), /not an ordinary file/],
    'below a link of the repository': [file('etc/passwd'), /do not make its tree/],
    'a changed file': [tampered((c) => { c.files[0].content = Buffer.from('evil').toString('base64'); }), /does not match its hash/],
    'a file twice': [tampered((c) => c.files.push(c.files[0])), /invalid path/],
    'another commit': [tampered((c) => { c.object = c.object.replace('AEGIS work item', 'x'); }), /not what it says/],
    'too many files': [tampered((c) => { c.files = Array.from({ length: 201 }, (_, i) => ({ path: `f${i}`, deleted: true })); }), /too many files/],
    'too large': [Buffer.alloc(MAX_PACKED + 1), /too large/],
    'a bomb': [gzipSync(Buffer.alloc(64 * 1024 * 1024)), /./],
    'not an archive': [Buffer.from('hello'), /./],
  };
  for (const [name, [bytes, why]] of Object.entries(cases)) {
    const want = { ...checkpoint, sha256: sha256(bytes) };
    const r = await prepareWorkspace({ mount: b, spec, placement: { generation: 2, checkpoint: want }, fetchCheckpoint: async () => bytes });
    assert.match(r.error ?? '', /^workspace_restore_failed/, name);
    assert.match(r.error, why, name);
    assert.ok(!existsSync(join(itemDir, 'app')), `${name}: no checkout`);
    assert.ok(!existsSync(outside), name);
  }
  assert.throws(() => readCheckpoint(data, { ...checkpoint, sha256: '0'.repeat(64) }), /its hash/);
  assert.ok(readCheckpoint(data, checkpoint));
});

test('a stop is over only when nothing of the run is left, and drops what moved away', async (t) => {
  const { a } = twoNodes(t);
  const ws = await prepareWorkspace({ mount: a, spec });
  const cancels = createRunCancelRegistry();
  const run = cancels.begin('run_1');
  let containers = 1;
  const stop = createStopHandler({ cancel: cancels.cancel, holds: cancels.holds, removeContainers: async () => containers === 0,
    drop: (workItemId, generation) => dropWorkItem({ baseDir: workItemsDir({ mount: a }), workItemId, generation }) });
  const ask = { run_id: 'run_1', work_item_id: 'wi_1', generation: 2 };
  assert.deepEqual(await stop(ask), { state: 'stopping' });
  assert.ok(run.cancelled);
  run.end();
  assert.deepEqual(await stop(ask), { state: 'stopping' }, 'its container is still there');
  assert.ok(existsSync(ws.dir));
  containers = 0;
  assert.deepEqual(await stop(ask), { state: 'gone' });
  assert.ok(!existsSync(ws.dir));
  assert.match((await stop({ run_id: '../x' })).error, /invalid/);

  // The item came back later: its new checkout is not the one to drop.
  const back = await prepareWorkspace({ mount: a, spec, placement: { generation: 3 } });
  await stop(ask);
  assert.ok(existsSync(back.dir));
});

test('the containers that a crashed daemon left are removed by the name of the run', async () => {
  const asked = [];
  const docker = (list) => async (args) => { asked.push(args.join(' ')); return args[0] === 'ps' ? list : { ok: true }; };
  assert.equal(await removeRunContainers('run_1', { docker: docker({ ok: true, stdout: '0123456789ab\nfedcba987654\n' }) }), true);
  assert.deepEqual(asked, ['ps -aq --filter name=^aegis-run_1-a[0-9]+$', 'rm -f 0123456789ab fedcba987654']);
  assert.equal(await removeRunContainers('run_1', { docker: docker({ ok: true, stdout: '' }) }), true);
  assert.equal(await removeRunContainers('run_1', { docker: docker({ ok: false }) }), false, 'docker did not answer');
  assert.equal(await removeRunContainers('run_1', { docker: docker({ ok: false, missing: true }) }), true);
  assert.equal(await removeRunContainers('x --all', { docker: docker({ ok: true, stdout: '' }) }), false);
});
