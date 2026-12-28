import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { gunzipSync } from 'node:zlib';
import { createChangeExport } from '../change_export.mjs';
import { snapshot } from '../executors/trusted_repo.mjs';
import { runHarnessVerify } from '../executors/verify_commands.mjs';
import { prepareWorkspace } from '../executors/workitem_workspace.mjs';

const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();

async function workItem(t) {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-export-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(repo, { recursive: true });
  writeFileSync(join(repo, 'old.txt'), 'old\n');
  writeFileSync(join(repo, 'a.txt'), 'one\n');
  git(repo, 'init', '-q');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'init');
  const ws = await prepareWorkspace({ mount: `${join(tmp, 'workspaces')}:/w`, spec: { work_item_id: 'wi_1', repository: 'acme/demo' } });
  const ask = createChangeExport({ baseDir: () => dirname(dirname(ws.dir)) });
  const verify = () => runHarnessVerify({ repo: ws.harness, dir: ws.dir, spec: { max_added_lines: 1e6 }, image: 'none', tmp: dirname(ws.harness) });
  return { ...ws, verify, ask: (commit, extra) => ask({ work_item_id: 'wi_1', repository: 'acme/demo', commit, offset: 0, ...extra }) };
}

test('the verified change is given out in parts that add up', async (t) => {
  const ws = await workItem(t);
  const big = randomBytes(900 * 1024); // does not compress: needs two parts
  writeFileSync(join(ws.dir, 'big.bin'), big);
  writeFileSync(join(ws.dir, 'a.txt'), 'two\n');
  rmSync(join(ws.dir, 'old.txt'));
  const r = await ws.verify();
  writeFileSync(join(ws.dir, 'a.txt'), 'changed after verification\n');

  const parts = [];
  let size;
  let sha;
  do {
    const part = await ws.ask(r.commit_sha, { offset: Buffer.concat(parts).length });
    assert.equal(part.error, undefined);
    ({ size, sha256: sha } = part);
    parts.push(Buffer.from(part.data, 'base64'));
  } while (Buffer.concat(parts).length < size);
  assert.equal(parts.length, 2);
  assert.equal(createHash('sha256').update(Buffer.concat(parts)).digest('hex'), sha);
  const change = JSON.parse(gunzipSync(Buffer.concat(parts)));
  assert.deepEqual([change.commit, change.tree, change.base], [r.commit_sha, r.tree_sha, r.base_sha]);
  assert.deepEqual(change.files.map((f) => [f.path, f.added, f.deleted]), [['a.txt', false, undefined], ['big.bin', true, undefined], ['old.txt', undefined, true]]);
  assert.equal(Buffer.from(change.files[0].content, 'base64').toString(), 'two\n');
  assert.ok(Buffer.from(change.files[1].content, 'base64').equals(big));
});

test('only the verified commit leaves the node, and only within limits', async (t) => {
  const ws = await workItem(t);
  writeFileSync(join(ws.dir, 'a.txt'), 'two\n');
  const unverified = await snapshot({ repo: ws.harness, dir: ws.dir });
  assert.match((await ws.ask(unverified.commit)).error, /./);
  const r = await ws.verify();
  writeFileSync(join(ws.dir, 'a.txt'), 'three\n');
  assert.match((await ws.ask((await snapshot({ repo: ws.harness, dir: ws.dir })).commit)).error, /not the one that passed/);
  for (const bad of [{ work_item_id: '../x' }, { repository: 'acme/..' }, { repository: 'a/b/c' }, { commit: 'HEAD' }]) {
    assert.match((await ws.ask(r.commit_sha, bad)).error, /^invalid/);
  }
  assert.match((await ws.ask(r.commit_sha, { work_item_id: 'wi_2' })).error, /does not hold/);

  writeFileSync(join(ws.dir, 'huge.bin'), Buffer.alloc(6 * 1024 * 1024));
  assert.match((await ws.ask((await ws.verify()).commit_sha)).error, /larger than/);
  rmSync(join(ws.dir, 'huge.bin'));
  for (let i = 0; i < 201; i += 1) writeFileSync(join(ws.dir, `f${i}`), '');
  assert.match((await ws.ask((await ws.verify()).commit_sha)).error, /too many files/);
});
