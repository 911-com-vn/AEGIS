import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { hostBinaryResolver, preflightDispatch, probeRepoToolRequirements } from '../preflight.mjs';
import { compareSemver, meetsMinimumRuntimeVersion } from '../runtime_blocklist.mjs';
import { canRunWorktreeSetupHooks, createWorktree, discardWorktree, serializeWorktreeOp, trustWorktreeRepo } from '../worktree.mjs';
import { stageDir, syncClaudeStaging, verifyStagingReadability } from '../claude_staging.mjs';
import { loadAuthCredentialEnvelope, probeAuthStatus } from '../auth_probe.mjs';
import { effectiveHookRunStatus, flushHookSpool, handleHookEventLine, startHookEventTail } from '../hook_events.mjs';
import { appendHookSpool } from '../hook_spool.mjs';
import { createTunnel } from '../tunnel.mjs';
import { startHeartbeatLoop, touchHeartbeat } from '../watchdog.mjs';
import { acquireInstanceLock } from '../instance_lock.mjs';
import { classifyProviderError } from '../diagnostics.mjs';
import { buildSafeChildEnv, pickEngineEnv } from '../env_allowlist.mjs';
import { runCodingAgent, stopCodingAgentProcess } from '../executors/coding_agent.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const daemonDir = path.join(here, '..');

test('Milestone 2 preflight & runtime_blocklist wiring', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-m2-pf-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));

  // mergePathSegments deduplication in hostBinaryResolver
  const binName = process.platform === 'win32' ? 'mytool.cmd' : 'mytool';
  const binPath = path.join(dir, binName);
  fs.writeFileSync(binPath, 'echo ok\n');
  if (process.platform !== 'win32') fs.chmodSync(binPath, 0o755);
  const sep = process.platform === 'win32' ? ';' : ':';
  const resolve = hostBinaryResolver({ PATH: `${dir}${sep}${dir}` });
  assert.ok(resolve('mytool'));

  // isBlockedRuntimeVersion / meetsMinimumRuntimeVersion enforcement in preflightDispatch
  const blocked = preflightDispatch('opencode', {
    imagePresent: () => true,
    version: '2.3.1',
  });
  assert.equal(blocked.ok, false);
  assert.equal(blocked.checks[0].reason, 'blocked');
  assert.match(blocked.error, /blocklisted/);

  const belowMin = preflightDispatch('agy', {
    resolveBin: () => binPath,
    version: '1.0.0',
  });
  assert.equal(belowMin.ok, false);
  assert.match(belowMin.error, /below minimum/);

  // compareFlexibleVersions calendar comparison inside runtime_blocklist
  assert.equal(compareSemver('2026.10.22', '2026.10.21'), 1);
  assert.equal(meetsMinimumRuntimeVersion('cursor', '2026.10.20').ok, false);
  assert.equal(meetsMinimumRuntimeVersion('cursor', '2026.10.21').ok, true);

  // resolveAgentExecutable managed fallback
  const managed = preflightDispatch('agy', {
    resolveBin: () => null,
    managedBinaryPath: '/opt/managed/agy',
  });
  assert.equal(managed.ok, true);
  assert.equal(managed.checks[0].source, 'managed');

  // probeRepoToolRequirements with mapWithConcurrency + memoizeSuccessful
  fs.writeFileSync(path.join(dir, 'go.mod'), 'module example.com/test\n');
  let goCalls = 0;
  const repoRes = await probeRepoToolRequirements({
    workspaceDir: dir,
    resolveBin: (cmd) => {
      if (cmd === 'go') goCalls += 1;
      return cmd === 'go' ? '/usr/local/bin/go' : null;
    },
  });
  assert.equal(goCalls, 1);
  assert.deepEqual(repoRes.missing, []);
});

test('Milestone 2 worktree & claude_staging wiring', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-m2-wt-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));

  // Non-git folder workspace via inspectWorkspaceKind
  const wt = createWorktree({ repoDir: dir, workspaceId: 'ws_folder', slug: 's1' });
  assert.equal(wt.kind, 'folder');
  assert.equal(wt.reused, true);
  assert.equal(wt.path, path.resolve(dir));

  // Trust store gating
  assert.equal(canRunWorktreeSetupHooks(dir), false);
  trustWorktreeRepo(dir);
  assert.equal(canRunWorktreeSetupHooks(dir), true);

  // Archive hook env on discardWorktree + serializeWorktreeOp
  let seenHookEnv = null;
  const sub = path.join(dir, 'wt-sub');
  fs.mkdirSync(sub);
  await serializeWorktreeOp('ws_folder', () => {
    discardWorktree({
      repoDir: dir,
      path: sub,
      workspaceId: 'ws_folder',
      onArchiveHook: (env) => { seenHookEnv = env; },
    });
  });
  assert.equal(seenHookEnv?.AEGIS_HOOK_PHASE, 'archive');
  assert.equal(seenHookEnv?.AEGIS_WORKSPACE_ID, 'ws_folder');

  // worktreeEnvPaths + atomic json write in claude_staging
  const hostHome = path.join(dir, 'claude-home');
  const hostClaudeJson = path.join(dir, 'claude.json');
  fs.mkdirSync(hostHome, { recursive: true });
  fs.writeFileSync(path.join(hostHome, 'settings.json'), JSON.stringify({ model: 'sonnet' }));
  fs.writeFileSync(hostClaudeJson, JSON.stringify({ mcpServers: {} }));
  const env = {
    AEGIS_WORKTREE_ISOLATE: '1',
    AEGIS_WORKTREE_PATH: dir,
    AEGIS_NODE_ID: 'node_wt_1',
    AEGIS_CLAUDE_HOST_HOME: hostHome,
    AEGIS_CLAUDE_JSON: hostClaudeJson,
    AEGIS_CONTAINER_MCP: '{}',
  };
  assert.ok(stageDir(env).includes('node_wt_1'));
  const staged = syncClaudeStaging({ env, engine: 'claude' });
  assert.equal(staged.synced, true);
  const readCheck = verifyStagingReadability({ env, platform: 'win32' });
  assert.equal(readCheck.ok, true);
});

test('Milestone 2 auth_probe, hook_events, watchdog, instance_lock, diagnostics, env_allowlist, coding_agent', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-m2-misc-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));

  // auth_probe drift + session candidates + credential envelope
  const authRes = await probeAuthStatus('claude', {
    run: () => ({ stdout: JSON.stringify({ loggedIn: true, email: 'new@example.com' }), stderr: '' }),
    expectedAccount: { email: 'old@example.com' },
    homeDir: '/home/tester',
  });
  assert.equal(authRes.drift?.drifted, true);
  assert.ok(authRes.sessionCandidates.includes('/home/tester/.claude.json'));
  const envLoad = loadAuthCredentialEnvelope({});
  assert.equal(envLoad.loaded, false);

  // hook_events precedence + spool + tail deleted-dir safety
  const spoolFile = path.join(dir, 'spool.ndjson');
  appendHookSpool(spoolFile, { subject: 'aegis.v1.ws.run.n.r.stdout', raw: '{}' });
  const drained = [];
  assert.equal(flushHookSpool(spoolFile, (ev) => drained.push(ev)), 1);
  assert.equal(drained.length, 1);

  const tracker = {};
  handleHookEventLine(JSON.stringify({ name: 'OSC7501', payload: { state: 'busy' } }), { statusTracker: tracker });
  assert.equal(effectiveHookRunStatus(tracker).state, 'busy');
  const tail = startHookEventTail(path.join(dir, 'missing-dir', 'feed.ndjson'), { onLine: () => {}, pollMs: 20 });
  tail.stop();

  // watchdog atomic heartbeat + sleep compensation
  const hbFile = path.join(dir, 'hb.json');
  touchHeartbeat(hbFile, 1000);
  let staleCalled = false;
  const stopHb = startHeartbeatLoop({
    filePath: hbFile,
    intervalMs: 10,
    maxStaleMs: 100,
    now: () => 5000,
    getPowerEvents: () => [{ event: 'suspend', observedAt: 1500 }],
    onStale: () => { staleCalled = true; },
  });
  await new Promise((r) => setTimeout(r, 35));
  stopHb();
  assert.equal(staleCalled, false);

  // instance_lock atomic write
  const lockFile = path.join(dir, 'node.lock.json');
  const lock = acquireInstanceLock(lockFile, { nodeId: 'n_test' });
  assert.equal(lock.ok, true);
  lock.release();

  // diagnostics cause chain + network hint
  const inner = Object.assign(new Error('socket reset'), { code: 'ECONNRESET' });
  const outer = new Error('upstream request failed', { cause: inner });
  const diag = classifyProviderError(outer);
  assert.equal(diag.category, 'network');
  assert.match(diag.networkHint, /reset by remote peer/i);

  // env_allowlist buildSafeChildEnv keeps pickEngineEnv strict while propagating proxy NO_PROXY
  assert.deepEqual(pickEngineEnv('agy', {}), {});
  assert.ok(buildSafeChildEnv('agy', { HTTP_PROXY: 'http://p:8080' }).NO_PROXY.includes('127.0.0.1'));

  // coding_agent stopCodingAgentProcess + bounded error handling (without spawning real CLIs)
  const killCalls = [];
  const fakeChild = { pid: 4242, exitCode: null, kill: () => killCalls.push('kill') };
  stopCodingAgentProcess(fakeChild, {
    platform: 'win32',
    runSync: (cmd, args) => killCalls.push([cmd, ...args]),
  });
  assert.ok(killCalls.some((c) => Array.isArray(c) && c[0] === 'taskkill' && c.includes('4242')));
  assert.ok(killCalls.includes('kill'));

  const evs = [];
  runCodingAgent('qodercli', 'hi', (e) => evs.push(e), { env: { PATH: '' } });
  await new Promise((r) => setTimeout(r, 50));
  assert.ok(evs.some((e) => e.kind === 'error' || e.kind === 'eof'));

  // tunnel close aborting pending reconnect cleanly
  const tunnel = createTunnel({ url: 'ws://127.0.0.1:1', nodeId: 'n_close', onEvent: () => {} });
  await tunnel.close();
});

test('Milestone 2 daemon.mjs source-level wiring coverage', () => {
  const src = readFileSync(path.join(daemonDir, 'daemon.mjs'), 'utf8');
  for (const needle of [
    'skipOversized: true',
    'createNatsPermissionRequester',
    'ackBatcher.ack',
    'eventBackpressure.push',
    'lifecycle.canAccept()',
    'exitTracker.markExited',
    'NODE_EXTRA_CA_CERTS: caBundle',
    'runtimeBreaker.canAttempt()',
    'buildStallStackReport',
    'shouldIdleRestart',
    'checkCliUpdateAvailable',
    'createCoalescedPass',
    'selectPrunableVersions',
    'mergeLivePolicyFlags',
    'timelineLanePriority',
    'buildHandoffPacket',
    'appendWorkStep',
    'shouldPrepareCompaction',
    'createCacheExpiryCompactor',
    'runTransientWithRetry',
    'createSubagentTracker',
    'shouldDeferDoneForSubagent',
    'buildSafeChildEnv',
    'isPathInsideWorkspace',
    'runToolHookFailOpen',
    'probeRepoToolRequirements',
    'loadAuthCredentialEnvelope',
  ]) {
    assert.ok(src.includes(needle), `daemon.mjs missing wiring for: ${needle}`);
  }
});
