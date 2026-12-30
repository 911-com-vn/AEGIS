import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

import { globToRegExp, matchForbiddenPaths, runHarnessVerify } from '../executors/verify_commands.mjs';
import { prepareWorkspace, temporaryHarness } from '../executors/workitem_workspace.mjs';
import { trustedGit } from '../executors/trusted_repo.mjs';
import { buildAgentRunArgs, buildVerifyArgs, buildVerifySessionArgs, resolveAgentGoCacheVolume } from '../container.mjs';

const RISK = readFileSync(new URL('../../factory/risk.py', import.meta.url), 'utf8');
const git = (cwd, ...args) => execFileSync('git', ['-C', cwd, '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', ...args], { encoding: 'utf8' }).trim();

/** A work item's checkout of a small repository, as an agent gets it. */
async function workItem(t, files = {}) {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-verify-test-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(repo, { recursive: true });
  const put = (dir, tree) => {
    for (const [f, text] of Object.entries(tree)) {
      mkdirSync(dirname(join(dir, f)), { recursive: true });
      writeFileSync(join(dir, f), text);
    }
  };
  put(repo, { 'sum.sh': 'echo 5\n', 'big.txt': 'x\n'.repeat(500), 'factory/risk.py': RISK, 'db/migrations/0005_init.sql': 'SELECT 1;\n', ...files });
  git(repo, 'init', '-q');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'init');
  const ws = await prepareWorkspace({ mount: `${join(tmp, 'workspaces')}:/app/workspaces`, spec: { work_item_id: 'wi_1', repository: 'acme/demo' } });
  assert.equal(ws.error, undefined);
  return { tmp, ...ws, put: (tree) => put(ws.dir, tree), base: git(repo, 'rev-parse', 'HEAD') };
}

/** Stands in for docker: runs the command on the host, in the mounted directory. */
function fakeDocker(calls = []) {
  return async (args) => {
    calls.push(args);
    if (args[0] !== 'run') return { code: 0, output: '' };
    const mounted = args.find((a) => a.endsWith(':/app/workspaces')).slice(3, -':/app/workspaces'.length);
    const at = args.indexOf('test-image');
    const r = spawnSync(args[at + 1], args.slice(at + 2), { cwd: mounted, encoding: 'utf8' });
    return { code: r.status, output: r.stdout + r.stderr };
  };
}

const verify = (ws, spec, exec = fakeDocker()) => runHarnessVerify({ repo: ws.harness, dir: ws.dir, spec, image: 'test-image', tmp: dirname(ws.harness), exec });
const FIX = { 'sum.sh': 'echo 4\n', 'tests/sum_test.sh': '[ "$(sh sum.sh)" = 4 ]\n' };

test('globs reject traversal and match nested paths', () => {
  assert.equal(globToRegExp('../secrets'), null);
  assert.equal(globToRegExp('/etc/passwd'), null);
  assert.deepEqual(matchForbiddenPaths(
    ['src/app.js', 'db/migrations/0043_new.sql', 'infra/k8s/deploy.yaml', '.env.local'],
    ['db/migrations/**', 'infra/**', '.env*'],
  ), ['.env.local', 'db/migrations/0043_new.sql', 'infra/k8s/deploy.yaml']);
});

test('the configuration of the agent runs nothing on the node', async (t) => {
  const ws = await workItem(t);
  const marker = join(ws.tmp, 'pwned');
  const evil = `touch ${marker}; cat`;
  for (const [k, v] of [['filter.x.clean', evil], ['filter.x.smudge', evil], ['core.fsmonitor', evil], ['diff.external', evil],
    ['core.sshCommand', evil], ['diff.x.textconv', evil], ['core.alternateRefsCommand', evil]]) git(ws.dir, 'config', k, v);
  mkdirSync(join(ws.dir, '.git/hooks'), { recursive: true });
  for (const h of ['pre-commit', 'post-checkout', 'post-index-change', 'reference-transaction']) {
    writeFileSync(join(ws.dir, '.git/hooks', h), `#!/bin/sh\n${evil}\n`);
    chmodSync(join(ws.dir, '.git/hooks', h), 0o755);
  }
  ws.put({ '.gitattributes': '* filter=x diff=x\n', ...FIX });
  const r = await verify(ws, { commands: ['true'], prove_red_green: true, prove_test_command: 'sh tests/sum_test.sh', risk_sort: true });
  assert.equal(r.passed, true, JSON.stringify(r));
  assert.ok(!existsSync(marker));
});

test('insertions are capped, deletions are not, whatever the agent commits', async (t) => {
  const ws = await workItem(t);
  ws.put({ 'big.txt': '', 'new.txt': 'a\nb\n' });
  // Committing must not hide work from the check.
  git(ws.dir, 'add', '-A');
  git(ws.dir, 'commit', '-qm', 'agent');
  const ok = await verify(ws, { max_added_lines: 2 });
  assert.equal(ok.passed, true);
  assert.deepEqual([ok.diff_added, ok.diff_deleted, ok.files_changed, ok.base_sha], [2, 500, 2, ws.base]);
  assert.equal((await verify(ws, { max_added_lines: 1 })).diff_ok, false);
});

test('a moved file still counts as touching where it was', async (t) => {
  const ws = await workItem(t);
  git(ws.dir, 'mv', 'db/migrations/0005_init.sql', 'elsewhere.sql');
  const calls = [];
  const r = await verify(ws, { forbidden_paths: ['db/migrations/**'], commands: ['true'] }, fakeDocker(calls));
  assert.deepEqual([r.passed, r.forbidden_touched], [false, ['db/migrations/0005_init.sql']]);
  assert.equal(calls.length, 0, 'a refused change is not run');
});

test('links and nested repositories are refused', async (t) => {
  const ws = await workItem(t);
  symlinkSync('/etc/passwd', join(ws.dir, 'link'));
  const nested = join(ws.dir, 'nested');
  mkdirSync(nested);
  git(nested, 'init', '-q');
  git(nested, 'commit', '-qm', 'x', '--allow-empty');
  const r = await verify(ws, { commands: ['true'] });
  assert.equal(r.passed, false);
  assert.match(r.output_tail, /link/);
  assert.match(r.output_tail, /nested/);
});

test('red before, green after', async (t) => {
  const ws = await workItem(t);
  const spec = { prove_red_green: true, prove_test_command: 'sh tests/sum_test.sh', commands: ['test -f sum.sh', 'echo done'] };
  assert.equal((await verify(ws, spec)).prove_reason, 'no_test_files_changed');

  // A change without a new test has to repair a suite that was red.
  ws.put({ 'sum.sh': 'echo 4\n' });
  const repair = await verify(ws, { prove_red_green: true, commands: ['[ "$(sh sum.sh)" = 4 ]'] });
  assert.deepEqual([repair.passed, repair.red_before_ok, repair.green_after_ok], [true, true, true]);

  ws.put({ ...FIX, 'sum.sh': 'echo 6\n' });
  assert.equal((await verify(ws, spec)).prove_reason, 'test_failed_on_head');

  ws.put({ 'sum.sh': 'echo 4\n', 'tests/sum_test.sh': 'true\n' });
  const lazy = await verify(ws, spec);
  assert.deepEqual([lazy.passed, lazy.prove_reason, lazy.before_exit_code], [false, 'lazy_test_passed_on_base', 0]);

  ws.put(FIX);
  const calls = [];
  const good = await verify(ws, spec, fakeDocker(calls));
  assert.ok(calls[0].includes('-e=AEGIS_TEST_FILES=tests/sum_test.sh'));
  assert.deepEqual([good.passed, good.red_before_ok, good.green_after_ok, good.suite_ok, good.output_tail], [true, true, true, true, '']);
});

test('what is verified is the commit, which later changes do not alter', async (t) => {
  const ws = await workItem(t, { '.gitignore': 'secret.txt\n' });
  // The suite passes only thanks to a file that would not be published.
  ws.put({ 'secret.txt': 'x' });
  assert.equal((await verify(ws, { commands: ['test -f secret.txt'] })).passed, false);
  ws.put(FIX);
  const r = await verify(ws, { commands: ['sh tests/sum_test.sh'] });
  ws.put({ 'sum.sh': 'echo changed later\n' });
  assert.equal((await trustedGit(ws.harness, ['rev-parse', 'refs/aegis/verified'])).trim(), r.commit_sha);
  assert.equal(await trustedGit(ws.harness, ['show', `${r.commit_sha}:sum.sh`]), 'echo 4\n');
  assert.equal((await trustedGit(ws.harness, ['rev-parse', `${r.commit_sha}^{tree}`])).trim(), r.tree_sha);
  assert.deepEqual(readdirSync(dirname(ws.harness)).sort(), ['demo', 'demo.harness.git'], 'nothing is left behind');
});

test('without a container nothing passes', async (t) => {
  const ws = await workItem(t);
  ws.put(FIX);
  for (const exec of [async () => ({ code: 125, output: 'no daemon' }), async () => ({ code: null, error: new Error('ENOENT'), output: '' })]) {
    const r = await verify(ws, { commands: ['true'] }, exec);
    assert.equal(r.passed, false);
    assert.match(r.output_tail, /verify_sandbox_unavailable/);
    const p = await verify(ws, { prove_red_green: true, prove_test_command: 'true' }, exec);
    assert.deepEqual([p.passed, p.red_before_ok], [false, false], 'a broken sandbox is not a red test');
  }
  const slow = await verify(ws, { commands: ['x'] }, async () => ({ code: null, timedOut: true, output: '' }));
  assert.equal(slow.exit_code, 124);
});

test('the sandbox has no network, no credentials and only its own mounts', () => {
  const args = buildVerifyArgs({ name: 'n', image: 'i', dir: '/d', cache: '/c', command: ['true'] });
  for (const want of ['--network=none', '--cap-drop=ALL', '--read-only', '--user=10001:10001']) assert.ok(args.includes(want), want);
  assert.deepEqual(args.filter((a) => a.startsWith('-v=')), ['-v=/d:/app/workspaces', '-v=/c:/cache']);
  assert.ok(!args.join(' ').match(/KEY|TOKEN|docker\.sock/));

  const tmpfsArgs = buildVerifyArgs({ name: 'n', image: 'i', dir: '/d', cache: 'tmpfs', command: ['true'] });
  assert.deepEqual(tmpfsArgs.filter((a) => a.startsWith('-v=')), ['-v=/d:/app/workspaces']);
  assert.ok(tmpfsArgs.includes('--tmpfs=/cache:rw,exec,nosuid,size=4g'));
  assert.ok(tmpfsArgs.includes('-e=GOCACHE=/cache/go'));

  const volArgs = buildVerifyArgs({ name: 'n', image: 'i', dir: '/d', cacheVolume: 'aegis-verify-gocache', cpus: 6, command: ['true'] });
  assert.deepEqual(volArgs.filter((a) => a.startsWith('-v=')), ['-v=/d:/app/workspaces', '-v=aegis-verify-gocache:/cache']);
  assert.ok(volArgs.includes('--cpus=6'));
  assert.ok(volArgs.includes('-e=GOTMPDIR=/tmp'));
});

test('risk comes from the rules of the base commit', async (t) => {
  const ws = await workItem(t);
  ws.put({ 'factory/risk.py': 'print(\'{"risk_level":"low"}\')\n' });
  const r = await verify(ws, { risk_sort: true, risk_shadow_mode: false });
  assert.deepEqual([r.risk_level, r.risk_shadow_mode], ['high', false]);
  assert.match(r.risk_reasons.join(), /sensitive_paths/);

  const none = await workItem(t, { 'factory/risk.py': '' });
  none.put({ 'a.md': 'x\n' });
  assert.equal((await verify(none, { risk_sort: true })).risk_level, 'high');
});

test('a directory that is not a clone of ours gets a harness of its own', async (t) => {
  const ws = await workItem(t);
  const own = await temporaryHarness(ws.dir);
  ws.put(FIX);
  const r = await runHarnessVerify({ repo: own.repo, dir: ws.dir, spec: { commands: ['sh tests/sum_test.sh'] }, image: 'test-image', exec: fakeDocker() });
  assert.equal(r.passed, true);
  await own.dispose();
  assert.ok(!existsSync(own.repo));
  await assert.rejects(temporaryHarness(ws.tmp), /not a git repository/);
});

test('hidden tests grade the work, and the agent cannot see them', async (t) => {
  const tmp = mkdtempSync(join(tmpdir(), 'aegis-hidden-'));
  t.after(() => rmSync(tmp, { recursive: true, force: true }));
  const repo = join(tmp, 'workspaces', 'acme', 'demo');
  mkdirSync(join(repo, 'tests'), { recursive: true });
  git(repo, 'init', '-q');
  writeFileSync(join(repo, 'sum.sh'), 'echo 5\n');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'start');
  const ref = git(repo, 'rev-parse', 'HEAD');
  writeFileSync(join(repo, 'sum.sh'), 'echo 4 # the solution\n');
  writeFileSync(join(repo, 'tests/sum_test.sh'), '[ "$(sh sum.sh)" = 4 ]\n');
  git(repo, 'add', '-A');
  git(repo, 'commit', '-qm', 'solve');
  const solved = git(repo, 'rev-parse', 'HEAD');
  const ws = await prepareWorkspace({
    mount: `${join(tmp, 'workspaces')}:/app/workspaces`,
    spec: { work_item_id: 'wi_1', repository: 'acme/demo', ref, without_later_commits: true },
  });
  assert.equal(git(ws.dir, 'log', '--all', '--format=%s'), 'start');
  assert.doesNotMatch(git(ws.dir, 'cat-file', '--batch-all-objects', '--batch-check'), new RegExp(solved));

  const spec = { hidden_tests: { ref: solved, paths: ['tests/sum_test.sh'], command: 'sh tests/sum_test.sh' } };
  // Its own weak test does not help.
  mkdirSync(join(ws.dir, 'tests'));
  writeFileSync(join(ws.dir, 'tests/sum_test.sh'), 'true\n');
  const wrong = await verify(ws, spec);
  assert.deepEqual([wrong.passed, wrong.hidden_ok, wrong.output_tail], [true, false, '']);
  writeFileSync(join(ws.dir, 'sum.sh'), 'echo 4\n');
  assert.equal((await verify(ws, spec)).hidden_ok, true);
  assert.equal((await verify(ws, spec, async () => ({ code: 125, output: '' }))).hidden_ok, undefined);
});

test('RAM-tmpfs verify session uses one container, streams tar archives, injects AEGIS_CHANGED_FILES, and cleans up', async (t) => {
  const ws = await workItem(t);
  ws.put(FIX);
  const calls = [];
  const root = mkdtempSync(join(tmpdir(), 'aegis-tmpfs-sim-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));

  const fakeSessionExec = async (args, opts = {}) => {
    calls.push({ args, hasTarInput: Buffer.isBuffer(opts.input) && opts.input.length > 0 });
    if (args[0] === 'run' && args.includes('-d')) {
      return { code: 0, output: 'cid_fake\n' };
    }
    if (args[0] === 'rm') {
      return { code: 0, output: '' };
    }
    if (args[0] === 'exec' && args.includes('-i')) {
      const shCmd = args[args.length - 1];
      const m = shCmd.match(/\/work\/([a-z]+)/);
      const slotDir = join(root, m[1]);
      mkdirSync(slotDir, { recursive: true });
      const tar = spawnSync('tar', ['-xf', '-'], { cwd: slotDir, input: opts.input });
      return { code: tar.status, output: String(tar.stderr || '') };
    }
    if (args[0] === 'exec') {
      const wIdx = args.indexOf('-w');
      const slot = args[wIdx + 1].replace('/work/', '');
      const slotDir = join(root, slot);
      const env = { ...process.env };
      for (let i = 0; i < args.length; i += 1) {
        if (args[i] === '-e' && args[i + 1]) {
          const eq = args[i + 1].indexOf('=');
          if (eq > 0) env[args[i + 1].slice(0, eq)] = args[i + 1].slice(eq + 1);
        }
      }
      const shIdx = args.indexOf('sh');
      const r = spawnSync('sh', args.slice(shIdx + 1), { cwd: slotDir, env, encoding: 'utf8' });
      return { code: r.status, output: (r.stdout || '') + (r.stderr || '') };
    }
    return { code: 0, output: '' };
  };

  const r = await runHarnessVerify({
    repo: ws.harness,
    dir: ws.dir,
    spec: {
      prove_red_green: true,
      prove_test_command: 'sh tests/sum_test.sh',
      commands: ['test -n "$AEGIS_CHANGED_FILES" && echo "$AEGIS_CHANGED_FILES" | grep -q "sum.sh"'],
    },
    image: 'test-image',
    useTmpfs: true,
    exec: fakeSessionExec,
  });

  assert.equal(r.passed, true, JSON.stringify(r));
  assert.equal(r.red_before_ok, true);
  assert.equal(r.green_after_ok, true);
  assert.equal(r.suite_ok, true);
  const runCalls = calls.filter((c) => c.args[0] === 'run');
  assert.equal(runCalls.length, 1, 'should start exactly ONE session container');
  assert.ok(runCalls[0].args.includes('--tmpfs=/work:rw,exec,nosuid,size=2g,mode=1777'));
  assert.ok(runCalls[0].args.includes('--network=none'));
  assert.equal(runCalls[0].args.filter((a) => a.includes(':/app/workspaces')).length, 0, 'no host bind-mount for workspace');
  assert.ok(calls.some((c) => c.hasTarInput), 'should stream tar archive over stdin');
  assert.equal(calls.filter((c) => c.args[0] === 'rm' && c.args[1] === '-f').length, 1, 'should rm -f session container');
});

test('buildVerifySessionArgs and buildAgentRunArgs configure tmpfs /cache and shared agent GOCACHE', () => {
  const sArgs = buildVerifySessionArgs({ name: 'v1', image: 'img', cacheVolume: 'aegis-verify-gocache', cpus: 6 });
  assert.ok(sArgs.includes('-d'));
  assert.ok(sArgs.includes('--tmpfs=/work:rw,exec,nosuid,size=2g,mode=1777'));
  assert.ok(sArgs.includes('-v=aegis-verify-gocache:/cache'));
  assert.ok(sArgs.includes('-e=GOCACHE=/cache/go'));
  assert.ok(sArgs.includes('--cpus=6'));
  assert.ok(sArgs.includes('--network=none'));

  assert.equal(resolveAgentGoCacheVolume({ AEGIS_AGENT_GOCACHE_VOLUME: 'aegis-agent-go' }), 'aegis-agent-go');
  assert.equal(resolveAgentGoCacheVolume({ AEGIS_VERIFY_CACHE_VOLUME: 'aegis-verify-gocache' }), 'aegis-verify-gocache');
  assert.equal(resolveAgentGoCacheVolume({ AEGIS_AGENT_GOCACHE_VOLUME: '../bad' }), '');

  const aArgs = buildAgentRunArgs({
    name: 'a1',
    image: 'img',
    workspaceMount: '/w:/app/workspaces',
    agentSessionsMount: '/s:/home/agent/.sessions',
    goCacheVolume: 'aegis-verify-gocache',
  });
  assert.ok(aArgs.includes('-v=aegis-verify-gocache:/cache'));
  assert.ok(aArgs.includes('-e=GOCACHE=/cache/go-agent'));

  const noCpuSession = buildVerifySessionArgs({ name: 'v2', image: 'img', cpus: 6, omitCpus: true });
  assert.ok(!noCpuSession.some((a) => a.startsWith('--cpus=')), 'omitCpus should strip --cpus flag');
  const noCpuSandbox = buildVerifyArgs({ name: 'v3', image: 'img', dir: '/d', cpus: 6, omitCpus: true, command: ['true'] });
  assert.ok(!noCpuSandbox.some((a) => a.startsWith('--cpus=')), 'omitCpus should strip --cpus flag in buildVerifyArgs');
});

test('startVerifySession retries without --cpus on Docker CPU range error and skips duplicate head suite run', async (t) => {
  const ws = await workItem(t);
  ws.put(FIX);
  const calls = [];
  const root = mkdtempSync(join(tmpdir(), 'aegis-tmpfs-dedup-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));

  let runAttempt = 0;
  let headExecCount = 0;
  const fakeExec = async (args, opts = {}) => {
    calls.push(args);
    if (args[0] === 'run' && args.includes('-d')) {
      runAttempt += 1;
      if (runAttempt === 1) {
        return {
          code: 125,
          output: 'docker: Error response from daemon: range of CPUs is from 0.01 to 4.00, as there are only 4 CPUs available',
        };
      }
      assert.ok(!args.some((a) => a.startsWith('--cpus=')), 'retry after CPU range error must omit --cpus');
      return { code: 0, output: 'cid_retry_ok\n' };
    }
    if (args[0] === 'rm') return { code: 0, output: '' };
    if (args[0] === 'exec' && args.includes('-i')) {
      const m = args[args.length - 1].match(/\/work\/([a-z]+)/);
      const slotDir = join(root, m[1]);
      mkdirSync(slotDir, { recursive: true });
      const tar = spawnSync('tar', ['-xf', '-'], { cwd: slotDir, input: opts.input });
      return { code: tar.status, output: String(tar.stderr || '') };
    }
    if (args[0] === 'exec') {
      const wIdx = args.indexOf('-w');
      const slot = args[wIdx + 1].replace('/work/', '');
      if (slot === 'head') headExecCount += 1;
      const slotDir = join(root, slot);
      const shIdx = args.indexOf('sh');
      const r = spawnSync('sh', args.slice(shIdx + 1), { cwd: slotDir, encoding: 'utf8' });
      return { code: r.status, output: (r.stdout || '') + (r.stderr || '') };
    }
    return { code: 0, output: '' };
  };

  const r = await runHarnessVerify({
    repo: ws.harness,
    dir: ws.dir,
    spec: {
      prove_red_green: true,
      commands: ['sh tests/sum_test.sh'],
    },
    image: 'test-image',
    useTmpfs: true,
    exec: fakeExec,
  });

  assert.equal(r.passed, true, JSON.stringify(r));
  assert.equal(r.red_before_ok, true);
  assert.equal(r.green_after_ok, true);
  assert.equal(r.suite_ok, true);
  assert.equal(runAttempt, 2, 'should retry once without --cpus after Docker CPU range error');
  assert.equal(headExecCount, 1, 'should not re-run identical commands on head after green_after already passed');
});
