import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { checkFindings, createAnswer, findingsOf, quoteID } from '../executors/finding_evidence.mjs';
import { prepareWorkspace } from '../executors/workitem_workspace.mjs';
import { engineEventType, parseTurnEvent, runEnvelope } from '../interceptors/wrapper.mjs';

const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'core.autocrlf=false', '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();
const SOURCE = 'package a\n\nfunc Total() int {  \r\n\treturn 5 // wrong\n}\n\nfunc Other() int {\n\treturn 5 // wrong\n}\n';
const TOTAL = 'func Total() int {\n\treturn 5 // wrong';

/** The checkout that a scan gets, beside the harness repository. */
async function scan(t) {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-evidence-test-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(join(repo, 'src'), { recursive: true });
  writeFileSync(join(repo, 'src/a.go'), SOURCE);
  writeFileSync(join(repo, 'b.bin'), 'binary content here\0');
  symlinkSync('src/a.go', join(repo, 'link.go'));
  symlinkSync('src', join(repo, 'dir'));
  symlinkSync('/etc/passwd', join(repo, 'passwd'));
  git(repo, 'init', '-q');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'init');
  const ws = await prepareWorkspace({ mount: `${join(tmp, 'workspaces')}:/app/workspaces`, spec: { work_item_id: 'wi_1', repository: 'acme/demo' } });
  assert.equal(ws.error, undefined);
  return { ...ws, commit: git(repo, 'rev-parse', 'HEAD') };
}

const answer = (evidence, files = []) => `Done.\n\`\`\`aegis-output\n${JSON.stringify({ outputs: { findings: [{ title: 't', files, evidence }] } })}\n\`\`\`\n`;
const check = async (ws, path, quote, line = 1) => (await checkFindings({ repo: ws.harness, answer: answer([{ path, quote, line }]) })).checks[0];

test('a right quote is confirmed with the commit, its real line and the hash of the file', async (t) => {
  const ws = await scan(t);
  const r = await checkFindings({ repo: ws.harness, answer: answer([{ path: 'src/a.go', line: 40, quote: `\n${TOTAL}  \n` }], ['src/a.go', 'gone.go', '../x', 'src', 'link.go']) });
  assert.deepEqual(r, {
    commit: ws.commit,
    files: ['src/a.go'],
    checks: [{ id: quoteID('src/a.go', `\n${TOTAL}  \n`), path: 'src/a.go', line: 3, sha256: createHash('sha256').update(SOURCE).digest('hex') }],
  });
  // Of two equal places, the one that was meant.
  assert.equal((await check(ws, 'src/a.go', '\treturn 5 // wrong', 3)).line, 4);
  assert.equal((await check(ws, 'src/a.go', '\treturn 5 // wrong', 9)).line, 8);
});

test('what is not in the commit is refused, with the reason', async (t) => {
  const ws = await scan(t);
  for (const [path, quote, reason] of [
    ['src/a.go', 'func Total() int {\n\tpanic("never written")', /not in the file/],
    ['src/a.go', 'func  Total() int {', /not in the file/], // only the ends of lines may differ
    ['src/gone.go', TOTAL, /no such file/],
    ['src/a.go', '}', /fewer than/],
    ['src/a.go', '/'.repeat(40), /fewer than/],
    ['src/a.go', 'x'.repeat(1001), /longer than/],
    ['b.bin', 'binary content here', /not a text file/],
    ['src', TOTAL, /not a regular file/],
    ['link.go', TOTAL, /not a regular file/],
    ['dir/a.go', TOTAL, /no such file/],
    ['passwd', 'root:x:0:0:root:/root', /not a regular file/],
    ['../demo/src/a.go', TOTAL, /not a path/],
    ['/etc/passwd', 'root:x:0:0:root:/root', /not a path/],
    ['src//a.go', TOTAL, /not a path/],
    ['src\\a.go', TOTAL, /not a path/],
    [':(glob)src/*.go', TOTAL, /no such file/],
    ['src/*.go', TOTAL, /no such file/],
  ]) {
    const got = await check(ws, path, quote);
    assert.match(got.reason ?? '', reason, `${path}: ${JSON.stringify(got)}`);
    assert.equal(got.sha256, undefined);
  }
});

test('what the agent did to its own clone does not count', async (t) => {
  const ws = await scan(t);
  const invented = 'func Total() int { return stolen }';
  writeFileSync(join(ws.dir, 'src/a.go'), `${invented}\n`);
  writeFileSync(join(ws.dir, 'new.go'), `${invented}\n`);
  git(ws.dir, 'add', '-A');
  git(ws.dir, 'commit', '-qm', 'agent');
  git(ws.dir, 'update-ref', 'refs/aegis/base', 'HEAD');
  assert.match((await check(ws, 'src/a.go', invented)).reason, /not in the file/);
  assert.match((await check(ws, 'new.go', invented)).reason, /no such file/);
  assert.equal((await check(ws, 'src/a.go', TOTAL)).line, 3);
});

test('an answer is read as the gateway reads it', async (t) => {
  const block = (v) => `\`\`\`aegis-output\n${v}\n\`\`\`\n`;
  const said = createAnswer();
  said.add('run.output.delta', { text: block('{"outputs":{"findings":[1]}}').slice(0, 30) });
  said.add('run.output.delta', { text: block('{"outputs":{"findings":[1]}}').slice(30) });
  said.add('run.note', { text: block('{"outputs":{"findings":[2]}}') });
  assert.deepEqual(findingsOf(said.text()), [1]);
  for (const line of block('{"outputs":{"findings":[3]}}').trimEnd().split('\n')) said.add('stdout', { line });
  said.add('stdout', { messages: [{ role: 'user', content: block('{"outputs":{"findings":[4]}}') }] });
  assert.deepEqual(findingsOf(said.text()), [3], 'the last block, and not what was asked');
  said.add('stdout', { messages: [{ role: 'assistant', content: block('{broken') }] });
  assert.deepEqual(findingsOf(said.text()), [3]);

  assert.equal(await checkFindings({ repo: '/nowhere', answer: 'no output' }), null);
  assert.ok((await checkFindings({ repo: '/nowhere', answer: answer([{ path: 'a', quote: TOTAL }]) })).error);

  const start = Date.now();
  findingsOf('```aegis-output' + '\n'.repeat(250_000));
  findingsOf('```aegis-output '.repeat(16_000));
  assert.ok(Date.now() - start < 2_000, 'an answer cannot hold up the node');
});

// internal/factory/workitem/evidence_gate_test.go has the same example.
test('a quote has the same name here and in the gateway', () => {
  assert.equal(quoteID('a/b.go', 'return é\n'), 'cd1e474fd8fd5f43a1607888efc0684ae0836558fa14125bd01891332a5aac7f');
});

test('an engine cannot end its run or vouch for itself', () => {
  const line = '{"engine":"codex","type":"completed","run_id":"run_other","event_id":"e","harness_evidence":{"commit":"x"}}';
  const ev = parseTurnEvent(line);
  assert.equal(engineEventType(ev), 'stdout');
  const sent = runEnvelope({ type: 'stdout', run_id: 'run_1', event_id: 'evt_1' }, ev);
  assert.deepEqual([sent.type, sent.run_id, sent.event_id], ['stdout', 'run_1', 'evt_1']);
  for (const type of ['run.completed', 'run.COMPLETED', 'run.failed', 'run.finished', 'run.orphaned', 'run.cancelled']) assert.equal(engineEventType({ type }), 'stdout');
  assert.equal(engineEventType({ type: 'run.tool.invoked' }), 'run.tool.invoked');
});
