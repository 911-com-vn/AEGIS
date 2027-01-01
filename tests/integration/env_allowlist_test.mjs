// tests/integration/env_allowlist_test.mjs
//
// Contract for node-daemon/env_allowlist.mjs: only the env vars an engine
// DECLARES in engine_matrix.mjs may reach the agent. The regression this
// guards is the old prefix match /^(ANTHROPIC_|OPENAI_)/, which forwarded
// anything sharing a prefix.
//
// Run: node --test tests/integration/env_allowlist_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import {
  pickEngineEnv,
  extraEnvNames,
  withheldCredentialNames,
  EXTRA_ENV_VAR,
} from '../../node-daemon/env_allowlist.mjs';
import { authEnvFor } from '../../node-daemon/executors/engine_matrix.mjs';
import {
  resolveContainerEnv,
  warmPoolSize,
  normalizeIsolation,
  isolationRuntimeArgs,
  nodeSupportsIsolation,
  buildAgentRunArgs,
  buildDockerArgs,
  buildWarmSandboxArgs,
  buildSandboxExecArgs,
  createWarmPool,
  parseRunnerLabels,
  MAX_WARM_POOL_SIZE,
} from '../../node-daemon/container.mjs';

const ENV = {
  ANTHROPIC_API_KEY: 'sk-ant-real-key-1234567890',
  ANTHROPIC_AUTH_TOKEN: 'tok-real-1234567890',
  ANTHROPIC_BASE_URL: 'https://api.example/anthropic',
  ANTHROPIC_MODEL: 'some-model',
  CLAUDE_CODE_OAUTH_TOKEN: 'sk-ant-oat01-real-1234567890',
  // Same prefix, NOT declared: the regression case.
  ANTHROPIC_ADMIN_KEY: 'sk-ant-admin-MUST-NOT-LEAK',
  OPENAI_API_KEY: 'sk-openai-1234567890',
  OPENAI_BASE_URL: 'https://api.openai.com/v1',
  OPENAI_ORG_ID: 'org-MUST-NOT-LEAK',
  DEEPSEEK_API_KEY: 'sk-deepseek-1234567890',
  UNRELATED: 'x',
};

test('claude receives exactly its declared authEnv', () => {
  const got = Object.keys(pickEngineEnv('claude', ENV)).sort();
  assert.deepEqual(got, authEnvFor('claude').slice().sort());
});

test('THE REGRESSION: an undeclared var sharing a prefix is NOT forwarded', () => {
  const claude = pickEngineEnv('claude', ENV);
  assert.equal(claude.ANTHROPIC_ADMIN_KEY, undefined);
  assert.equal(claude.OPENAI_ORG_ID, undefined);
  assert.equal(claude.DEEPSEEK_API_KEY, undefined);
  assert.equal(claude.UNRELATED, undefined);
});

test('codex does not receive anthropic credentials', () => {
  const codex = pickEngineEnv('codex', ENV);
  assert.equal(codex.OPENAI_API_KEY, ENV.OPENAI_API_KEY);
  assert.equal(codex.ANTHROPIC_API_KEY, undefined);
  assert.equal(codex.ANTHROPIC_AUTH_TOKEN, undefined);
});

test('a host engine with no declared authEnv receives nothing', () => {
  assert.equal(authEnvFor('agy').length, 0);
  assert.deepEqual(pickEngineEnv('agy', ENV), {});
});

test('an unknown engine falls back to the default engine set, not to everything', () => {
  const got = pickEngineEnv('totally-made-up', ENV);
  assert.deepEqual(Object.keys(got).sort(), authEnvFor('claude').slice().sort());
});

test('empty and missing values are skipped', () => {
  const got = pickEngineEnv('codex', { OPENAI_API_KEY: '', OPENAI_BASE_URL: undefined });
  assert.deepEqual(got, {});
});

test('$EXTRA_ENV_VAR adds an explicitly named variable', () => {
  const env = { ...ENV, [EXTRA_ENV_VAR]: 'ANTHROPIC_ADMIN_KEY, OPENAI_ORG_ID' };
  const got = pickEngineEnv('claude', env);
  assert.equal(got.ANTHROPIC_ADMIN_KEY, ENV.ANTHROPIC_ADMIN_KEY);
  assert.equal(got.OPENAI_ORG_ID, ENV.OPENAI_ORG_ID);
});

test('extraEnvNames ignores junk instead of passing it through', () => {
  // A name that is not an identifier must never become an -e flag.
  assert.deepEqual(extraEnvNames({ [EXTRA_ENV_VAR]: 'GOOD_ONE, bad name, 1LEADING, ;rm -rf /, ok_2' }), [
    'GOOD_ONE',
    'ok_2',
  ]);
  assert.deepEqual(extraEnvNames({ [EXTRA_ENV_VAR]: '' }), []);
  assert.deepEqual(extraEnvNames({}), []);
});

test('withheldCredentialNames reports what exists here but did not cross', () => {
  const names = withheldCredentialNames('claude', ENV);
  assert.ok(names.includes('ANTHROPIC_ADMIN_KEY'));
  assert.ok(names.includes('DEEPSEEK_API_KEY'));
  assert.ok(!names.includes('ANTHROPIC_API_KEY'), 'declared vars are not withheld');
  assert.ok(!names.includes('UNRELATED'), 'only credential-looking names are reported');
});

test('W14 THE EGRESS LEAK GUARD: broker mode gives the container no real credential', () => {
  const res = resolveContainerEnv('claude', ENV, {
    egressBroker: true,
    brokerUrl: 'http://127.0.0.1:8088',
    workloadToken: 'wt.jwt-1234567890',
  });
  assert.equal(res.ok, true);
  assert.deepEqual(Object.keys(res.env).sort(), ['AEGIS_BROKER_URL', 'AEGIS_WORKLOAD_TOKEN']);
  assert.equal(res.env.AEGIS_BROKER_URL, 'http://127.0.0.1:8088');
  assert.equal(res.env.AEGIS_WORKLOAD_TOKEN, 'wt.jwt-1234567890');
  for (const key of ['ANTHROPIC_API_KEY', 'ANTHROPIC_AUTH_TOKEN', 'CLAUDE_CODE_OAUTH_TOKEN', 'ANTHROPIC_ADMIN_KEY', 'OPENAI_API_KEY', 'DEEPSEEK_API_KEY']) {
    assert.equal(res.env[key], undefined, key + ' leaked into a broker container');
  }
  assert.ok(!JSON.stringify(res.env).includes(ENV.ANTHROPIC_API_KEY), 'raw API key value leaked');
});

test('W14 broker mode fails closed when broker URL or workload token is missing', () => {
  const noUrl = resolveContainerEnv('claude', ENV, { egressBroker: true, brokerUrl: '', workloadToken: 'wt.jwt-1234567890' });
  assert.equal(noUrl.ok, false);
  assert.match(noUrl.error, /AEGIS_BROKER_URL/);
  const noToken = resolveContainerEnv('claude', ENV, { egressBroker: true, brokerUrl: 'http://127.0.0.1:8088', workloadToken: '' });
  assert.equal(noToken.ok, false);
  assert.match(noToken.error, /workload token/);
  const badUrl = resolveContainerEnv('codex', ENV, { egressBroker: true, brokerUrl: 'tcp://evil', workloadToken: 'wt' });
  assert.equal(badUrl.ok, false);
});

test('egressBroker off keeps the existing allowlist boundary', () => {
  const res = resolveContainerEnv('claude', ENV, { egressBroker: false });
  assert.equal(res.ok, true);
  assert.deepEqual(Object.keys(res.env).sort(), authEnvFor('claude').slice().sort());
  assert.equal(res.env.ANTHROPIC_ADMIN_KEY, undefined);
});

test('W13 isolation maps to docker runtimes and refuses unknown tiers (no downgrade)', () => {
  assert.equal(normalizeIsolation(''), 'container');
  assert.equal(normalizeIsolation(undefined), 'container');
  assert.equal(normalizeIsolation('gVisor'), 'gvisor');
  assert.throws(() => normalizeIsolation('firecracker'), /unknown isolation tier/);
  assert.deepEqual(isolationRuntimeArgs('container'), []);
  assert.deepEqual(isolationRuntimeArgs('gvisor'), ['--runtime=runsc']);
  assert.deepEqual(isolationRuntimeArgs('microvm'), ['--runtime=kata-runtime']);
  assert.throws(() => isolationRuntimeArgs('nope'), /unknown isolation tier/);

  const base = {
    name: 'aegis-run',
    image: 'img',
    workspaceMount: '/ws:/app/workspaces',
    agentSessionsMount: '/s:/home/agent/.sessions',
    network: 'bridge',
  };
  assert.ok(!buildAgentRunArgs(base).some((a) => a.startsWith('--runtime=')));
  assert.ok(buildAgentRunArgs({ ...base, isolation: 'gvisor' }).includes('--runtime=runsc'));
  assert.ok(buildAgentRunArgs({ ...base, isolation: 'microvm' }).includes('--runtime=kata-runtime'));
  assert.ok(buildDockerArgs({ ...base, sessionMount: '/s:/home/agent/.sessions', isolation: 'gvisor' }).includes('--runtime=runsc'));
  assert.throws(() => buildAgentRunArgs({ ...base, isolation: 'bogus' }), /unknown isolation tier/);

  assert.equal(nodeSupportsIsolation('container', []), true);
  assert.equal(nodeSupportsIsolation('gvisor', ['linux', 'isolation:gvisor']), true);
  assert.equal(nodeSupportsIsolation('gvisor', ['linux']), false);
  assert.equal(nodeSupportsIsolation('microvm', ['isolation:gvisor']), false);
});

test('W13 warm pool default is 0 (disabled) and env is clamped', () => {
  assert.equal(warmPoolSize({}), 0);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: '' }), 0);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: 'abc' }), 0);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: '-2' }), 0);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: '0' }), 0);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: '2' }), 2);
  assert.equal(warmPoolSize({ AEGIS_SANDBOX_WARM_POOL_SIZE: '999' }), MAX_WARM_POOL_SIZE);
});

test('W13 warm pool is single-use: claim -> exec -> destroy, never returned to pool', async () => {
  let seq = 0;
  const created = [];
  const destroyed = [];
  const pool = createWarmPool({
    size: 1,
    create: async () => { const h = { name: 'warm-' + (++seq) }; created.push(h.name); return h; },
    destroy: async (h) => { destroyed.push(h.name); },
  });
  const first = await pool.claim();
  assert.ok(first);
  assert.equal(first.name, created[0]);
  await pool.release(first);
  assert.deepEqual(destroyed, [first.name], 'release must destroy the sandbox, not keep it');
  const second = await pool.claim();
  assert.ok(second);
  assert.notEqual(second.name, first.name, 'a destroyed sandbox must never be handed out again');
  assert.ok(!destroyed.includes(second.name));
  await pool.release(second);
  await pool.close();
  assert.ok(destroyed.includes(first.name));
  assert.ok(destroyed.includes(second.name));
});

test('W13 warm sandbox args/exec keep the sandbox envelope and per-run env', () => {
  const warm = buildWarmSandboxArgs({
    name: 'w1', image: 'img', workspaceMount: '/ws:/app/workspaces',
    agentSessionsMount: '/s:/home/agent/.sessions', network: 'bridge', isolation: 'container',
  });
  assert.ok(warm.includes('--read-only'));
  assert.ok(warm.includes('--name=w1'));
  assert.ok(!warm.some((a) => a.startsWith('--runtime=')));
  const exec = buildSandboxExecArgs({ name: 'w1', env: { AEGIS_ENGINE: 'claude', AEGIS_MODEL: 'm' } });
  assert.equal(exec[0], 'exec');
  assert.ok(exec.includes('-e=AEGIS_ENGINE=claude'));
  assert.ok(exec.includes('-e=AEGIS_MODEL=m'));
  assert.deepEqual(exec.slice(-3), ['w1', 'node', '/app/agent-run.mjs']);
});

test('F17 runner labels parse and identity sends them over the tunnel', () => {
  assert.deepEqual(parseRunnerLabels('linux, docker,ISOLATION:gVisor, bad label, linux,'), ['linux', 'docker', 'isolation:gvisor']);
  assert.deepEqual(parseRunnerLabels(undefined), []);
  assert.deepEqual(parseRunnerLabels(['gpu:a100', 'linux']), ['gpu:a100', 'linux']);
  const tunnelSrc = readFileSync(join(import.meta.dirname, '..', '..', 'node-daemon', 'tunnel.mjs'), 'utf8');
  assert.ok(/kind:\s*'identity'[\s\S]{0,120}\blabels\b/.test(tunnelSrc), 'tunnel identity does not send runner labels');
  assert.ok(tunnelSrc.includes('parseRunnerLabels(opts.labels)'), 'tunnel does not sanitize its labels');
});

test('F17 daemon/agent-run wiring (source binding)', () => {
  const root = join(import.meta.dirname, '..', '..');
  const daemon = readFileSync(join(root, 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.match(daemon, /d\.model/, 'daemon does not read d.model');
  assert.match(daemon, /d\.reasoning_level/, 'daemon does not read d.reasoning_level');
  assert.match(daemon, /d\.isolation/, 'daemon does not read d.isolation');
  assert.match(daemon, /d\.egress_broker/, 'daemon does not read d.egress_broker');
  assert.match(daemon, /d\.workload_token/, 'daemon does not read d.workload_token');
  assert.ok(daemon.includes('resolveContainerEnv(engine, process.env'), 'daemon does not use the egress env boundary');
  assert.ok(daemon.includes('AEGIS_MODEL: model'), 'container env lacks per-run AEGIS_MODEL');
  assert.ok(daemon.includes('AEGIS_REASONING_LEVEL: reasoningLevel'), 'container env lacks per-run AEGIS_REASONING_LEVEL');
  assert.ok(daemon.includes('model, reasoningLevel'), 'host call lacks per-run selectors');
  assert.ok(daemon.includes('parseRunnerLabels(process.env.AEGIS_RUNNER_LABELS)'), 'daemon does not pass AEGIS_RUNNER_LABELS to the tunnel');
  assert.ok(daemon.includes('labels: runnerLabels'), 'createTunnel was not given node labels');
  assert.ok(daemon.includes('nodeSupportsIsolation(isolation, runnerLabels)'), 'daemon does not refuse unavailable isolation');
  assert.ok(daemon.includes('buildSandboxExecArgs'), 'daemon does not use the warm sandbox exec path');
  assert.ok(daemon.includes('warmPool.release(claimed)'), 'daemon does not destroy claimed warm sandboxes');
  assert.ok(!daemon.includes('process.env.AEGIS_MODEL ='), 'daemon must not mutate process.env per run');
  assert.ok(!daemon.includes('process.env.AEGIS_REASONING_LEVEL ='), 'daemon must not mutate process.env per run');

  const agentRun = readFileSync(join(root, 'node-daemon', 'agent-run.mjs'), 'utf8');
  assert.ok(agentRun.includes('process.env.AEGIS_MODEL'), 'agent-run does not read AEGIS_MODEL');
  assert.ok(agentRun.includes('process.env.AEGIS_REASONING_LEVEL'), 'agent-run does not read AEGIS_REASONING_LEVEL');
  assert.match(agentRun, /model,\s*\n?\s*reasoningLevel/, 'agent-run does not pass selectors to buildCodingAgentCommand');

  const deepseek = readFileSync(join(root, 'node-daemon', 'executors', 'deepseek.mjs'), 'utf8');
  assert.ok(deepseek.includes('opts.model || process.env.DEEPSEEK_MODEL'), 'deepseek ignores per-run model');
});
