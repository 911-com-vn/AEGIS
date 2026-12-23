// tests/integration/f20_high_node_failclosed_test.mjs — F20-F1 regression:
// self-improvement runs must stay on the egress broker boundary (no real API
// key fallback) and the dispatch payload's profile wins over process.env.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolveContainerEnv } from '../../node-daemon/container.mjs';

test('F20-F1 self-improvement without egress broker fails closed', () => {
  const res = resolveContainerEnv(
    'claude',
    { ANTHROPIC_API_KEY: 'sk-ant-real' },
    { egressBroker: false, contextKind: 'self_improvement' },
  );
  assert.equal(res.ok, false);
  assert.match(res.error, /egress_broker_required/);
  assert.equal(res.env, undefined);
});

test('F20-F1 brokerRequired fails closed even with other context kinds', () => {
  const res = resolveContainerEnv(
    'codex',
    { OPENAI_API_KEY: 'sk-real' },
    { egressBroker: false, brokerRequired: true },
  );
  assert.equal(res.ok, false);
  assert.match(res.error, /egress_broker_required/);
});

test('F20-F1 broker mode never forwards a real provider key', () => {
  const res = resolveContainerEnv(
    'claude',
    { ANTHROPIC_API_KEY: 'sk-ant-real', OPENAI_API_KEY: 'sk-real' },
    { egressBroker: true, contextKind: 'self_improvement', brokerUrl: 'http://127.0.0.1:9000', workloadToken: 'wtok' },
  );
  assert.equal(res.ok, true);
  assert.deepEqual(res.env, {
    AEGIS_BROKER_URL: 'http://127.0.0.1:9000',
    AEGIS_WORKLOAD_TOKEN: 'wtok',
  });
  assert.equal(res.env.ANTHROPIC_API_KEY, undefined);
  assert.equal(res.env.OPENAI_API_KEY, undefined);
});

test('F20-F1 broker mode without url or workload token fails closed', () => {
  const noUrl = resolveContainerEnv('claude', {}, { egressBroker: true, workloadToken: 'wtok' });
  assert.equal(noUrl.ok, false);
  assert.match(noUrl.error, /egress_broker_misconfigured/);
  const noTok = resolveContainerEnv('claude', {}, { egressBroker: true, brokerUrl: 'http://127.0.0.1:9000' });
  assert.equal(noTok.ok, false);
  assert.match(noTok.error, /egress_broker_misconfigured/);
});

test('F20-F1 normal non-broker container env path is unchanged', () => {
  const res = resolveContainerEnv(
    'claude',
    { ANTHROPIC_API_KEY: 'sk-test', PATH: '/usr/bin' },
    { egressBroker: false },
  );
  assert.equal(res.ok, true);
  assert.equal(res.env.ANTHROPIC_API_KEY, 'sk-test');
  assert.equal(res.env.PATH, undefined);
});

test('F20-F1 daemon forces broker for self_improvement and prefers payload profile', () => {
  const src = readFileSync(new URL('../../node-daemon/daemon.mjs', import.meta.url), 'utf8');
  assert.ok(
    src.includes("const egressBroker = d.egress_broker === true || contextKind === 'self_improvement';"),
    'daemon must force egress broker for self_improvement runs',
  );
  assert.ok(
    src.includes("const toolProfile = d.profile || process.env.AEGIS_PROFILE || '';"),
    'dispatch payload profile must win over process.env.AEGIS_PROFILE',
  );
  assert.ok(
    src.includes('resolveContainerEnv(engine, process.env, {') &&
      src.includes('egressBroker,') &&
      src.includes('contextKind,'),
    'daemon must propagate egressBroker / contextKind to resolveContainerEnv',
  );
});
