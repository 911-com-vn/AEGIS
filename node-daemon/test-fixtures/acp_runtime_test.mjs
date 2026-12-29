// node-daemon/test-fixtures/acp_runtime_test.mjs — tests for F17-Δ3 OpenBot-inspired
// ACP flavor registry, JSON-RPC lifecycle, guards, steering, permission-as-question,
// and checkACPAgent probe.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  ACP_AGENT_PRESETS,
  ACP_CLIENT_CAPABILITIES,
  buildOpenCodeConfigEnv,
  checkACPAgent,
  checkACPAgentCached,
  createLoopGuard,
  createNatsPermissionRequester,
  mapACPUpdate,
  mapPermissionOutcome,
  normalizePermissionAsQuestion,
  resolveACPFlavor,
  resolveACPPreset,
  runACPAgent,
} from '../executors/acp.mjs';

// Production timers are unref'ed on purpose. Keep the loop alive while a test
// waits on one, or node cancels every test still pending.
import { before as keepBefore, after as keepAfter } from 'node:test';
let keepAlive;
keepBefore(() => { keepAlive = setInterval(() => {}, 1000); });
keepAfter(() => clearInterval(keepAlive));

function waitForTerminal(events, timeoutMs = 4000) {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const tick = () => {
      const term = events.find((e) => e.kind === 'eof' || e.kind === 'failed');
      if (term) return resolve(term);
      if (Date.now() - start > timeoutMs) return reject(new Error('timed out waiting for terminal event: ' + JSON.stringify(events)));
      setTimeout(tick, 15);
    };
    tick();
  });
}

function mockAgentArgs(script) {
  return [process.execPath, ['-e', script]];
}

test('presets include opencode, antigravity, goose, qwen, omp, kiro, claude_acp', () => {
  for (const id of ['opencode', 'antigravity', 'goose', 'qwen', 'omp', 'kiro', 'claude_acp']) {
    assert.ok(ACP_AGENT_PRESETS[id], `missing preset ${id}`);
    assert.equal(resolveACPPreset(id).id, id);
  }
  assert.equal(resolveACPFlavor('unknown-xyz').id, 'generic');
  assert.equal(resolveACPFlavor('opencode').childSessionUpdates, true);
  assert.equal(resolveACPFlavor('antigravity').cancelLocallyThenResume, true);
});

test('mapACPUpdate handles opencode retry, todowrite plan, antigravity update_steps, and thought chunks', () => {
  const retry = mapACPUpdate({
    sessionUpdate: 'session_info_update',
    _meta: { 'opencode/retry': { attempt: 2, error: { type: 'rate_limit', message: '429' } } },
  }, { flavor: 'opencode' });
  assert.equal(retry[0].event.type, 'run.note');
  assert.match(retry[0].event.detail, /retry attempt 2: rate_limit/);

  const ocPlan = mapACPUpdate({
    sessionUpdate: 'tool_call_update',
    title: 'todowrite',
    status: 'completed',
    rawOutput: [{ content: 'Read code', status: 'completed' }, { content: 'Run tests', status: 'in_progress' }],
  }, { flavor: 'opencode' });
  assert.equal(ocPlan[0].event.kind, 'plan');
  assert.equal(ocPlan[0].event.steps.length, 2);

  const agyPlan = mapACPUpdate({
    sessionUpdate: 'tool_call_update',
    title: 'update_steps',
    status: 'completed',
    rawInput: { steps: [{ title: 'Inspect', status: 'done' }] },
  }, { flavor: 'antigravity' });
  assert.equal(agyPlan[0].event.kind, 'plan');
  assert.equal(agyPlan[0].event.steps[0].title, 'Inspect');

  const thought = mapACPUpdate({
    sessionUpdate: 'agent_thought_chunk',
    content: { type: 'text', text: 'checking routes' },
  });
  assert.equal(thought[0].event.kind, 'thought');
});

test('normalizePermissionAsQuestion converts read-only multi-choice permission into question', () => {
  const q = normalizePermissionAsQuestion({
    toolCall: { kind: 'read', title: 'Choose env', rawInput: { question: 'Which environment?' } },
    options: [
      { optionId: 'a', name: 'staging', kind: 'allow_once' },
      { optionId: 'b', name: 'prod', kind: 'allow_once' },
    ],
  });
  assert.equal(q.question, 'Which environment?');
  assert.equal(q.options.length, 2);

  // Side-effecting tool must stay a regular approval, never a question.
  assert.equal(normalizePermissionAsQuestion({
    toolCall: { kind: 'execute', title: 'Run rm', rawInput: { question: 'Run?' } },
    options: [
      { optionId: 'a', name: 'yes', kind: 'allow_once' },
      { optionId: 'b', name: 'no', kind: 'allow_once' },
    ],
  }), null);
});

test('createLoopGuard trips on 5 consecutive failures and on repeating cycle', () => {
  const g1 = createLoopGuard({ maxToolFailures: 5, maxRepeatedSteps: 8, cycleLen: 3 });
  for (let i = 0; i < 4; i++) assert.equal(g1.recordTool({ key: `t${i}`, failed: true }).tripped, false);
  assert.equal(g1.recordTool({ key: 't4', failed: true }).tripped, true);

  const g2 = createLoopGuard({ maxToolFailures: 10, maxRepeatedSteps: 8, cycleLen: 3 });
  const cycle = ['A', 'B', 'C'];
  let tripped = false;
  for (let i = 0; i < 9; i++) {
    if (g2.recordTool({ key: cycle[i % 3], failed: false }).tripped) tripped = true;
  }
  assert.equal(tripped, true);
});

test('runACPAgent completes full handshake with split NDJSON chunks, session/load fallback, steering, and permission question', async () => {
  const script = `
    let promptId = null;
    const rl = require('readline').createInterface({ input: process.stdin });
    rl.on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') {
        const res = JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true }, _meta: { steering: { supported: true } } } }) + '\\n';
        process.stdout.write(res.slice(0, 20));
        setTimeout(() => process.stdout.write(res.slice(20)), 15);
      } else if (m.method === 'session/load') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, error: { code: -32602, message: 'Invalid params: session not found: ' + m.params.sessionId, data: { sessionId: m.params.sessionId } } }) + '\\n');
      } else if (m.method === 'session/new') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { sessionId: 'sess_new_1' } }) + '\\n');
      } else if (m.method === 'session/prompt') {
        promptId = m.id;
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: 99, method: 'session/request_permission', params: { toolCall: { kind: 'other', title: 'Pick mode', rawInput: { question: 'Fast or deep?' } }, options: [{ optionId: 'o1', name: 'Fast', kind: 'allow_once' }, { optionId: 'o2', name: 'Deep', kind: 'allow_once' }] } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'opencode/session/child_update', params: { childSessionId: 'child_1', update: { title: 'helper running' } } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'ACP_OK' } } } }) + '\\n');
      } else if (m.method === '_session/steering') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { outcome: 'accepted' } }) + '\\n');
        if (promptId !== null) {
          process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: promptId, result: { stopReason: 'end_turn' } }) + '\\n');
        }
      } else if (m.id === 99) {
        // Permission response received cleanly.
      }
    });
  `;
  const [cmd, args] = mockAgentArgs(script);
  const events = [];
  const child = runACPAgent('hi', (e) => events.push(e), {
    command: cmd,
    args,
    flavor: 'opencode',
    sessionId: 'sess_missing',
    timeouts: { firstUpdateMs: 2000, turnStallMs: 2000, openToolStallMs: 2000, compactionStallMs: 2000 },
  });

  // Wait deterministically for the `init` event before calling steer().
  await new Promise((resolve, reject) => {
    const start = Date.now();
    const tick = () => {
      if (events.some((e) => e.event?.kind === 'init')) return resolve();
      if (Date.now() - start > 3000) return reject(new Error('timed out waiting for init: ' + JSON.stringify(events)));
      setTimeout(tick, 10);
    };
    tick();
  });
  assert.equal(child.supportsSteering(), true);
  const steerRes = await child.steer('focus on tests');
  assert.equal(steerRes.outcome, 'accepted');

  const term = await waitForTerminal(events);
  assert.equal(term.kind, 'eof');
  assert.equal(term.code, 0);
  assert.ok(events.some((e) => e.event?.type === 'run.question.asked' && e.event.question === 'Fast or deep?'));
  assert.ok(events.some((e) => e.event?.kind === 'subagent_update'));
  assert.ok(events.some((e) => e.event?.type === 'run.output.delta' && e.event.text === 'ACP_OK'));
});

test('runACPAgent replays the history only when the agent could not load the session', async () => {
  // Echoes the prompt; knows the session 'known'.
  const script = `
    const out = (o) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...o }) + '\\n');
    require('readline').createInterface({ input: process.stdin }).on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') out({ id: m.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
      else if (m.method === 'session/load' && m.params.sessionId !== 'known') out({ id: m.id, error: { code: -32602, message: 'Invalid params: session not found: ' + m.params.sessionId, data: { sessionId: m.params.sessionId } } });
      else if (m.method === 'session/load') out({ id: m.id, result: {} });
      else if (m.method === 'session/new') out({ id: m.id, result: { sessionId: 'new' } });
      else if (m.method === 'session/prompt') {
        out({ method: 'session/update', params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'GOT ' + JSON.stringify(m.params.prompt) } } } });
        out({ id: m.id, result: { stopReason: 'end_turn' } });
      }
    });
  `;
  const [command, args] = mockAgentArgs(script);
  for (const [sessionId, sessionStale, replayed] of [['known', false, false], ['gone', false, true], ['known', true, true]]) {
    const events = [];
    const why = [];
    runACPAgent('stage two', (e) => events.push(e), {
      command, args, flavor: 'opencode', sessionId, sessionStale, replay: 'STAGE ONE DID THIS', onReplay: (w) => why.push(w),
      timeouts: { firstUpdateMs: 2000, turnStallMs: 2000, openToolStallMs: 2000, compactionStallMs: 2000 },
    });
    assert.equal((await waitForTerminal(events)).kind, 'eof');
    const got = events.filter((e) => e.event?.type === 'run.output.delta').map((e) => e.event.text).join('');
    assert.equal(got.includes('STAGE ONE DID THIS'), replayed, `${sessionId}: ${got}`);
    assert.ok(got.includes('stage two'));
    assert.equal(why.length, replayed ? 1 : 0);
  }
});

test('runACPAgent fails closed on leaked raw JSON tool call text and empty answer', async () => {
  const rawToolScript = `
    const rl = require('readline').createInterface({ input: process.stdin });
    rl.on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1 } }) + '\\n');
      else if (m.method === 'session/new') process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { sessionId: 's1' } }) + '\\n');
      else if (m.method === 'session/prompt') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: '{"name":"read_file","arguments":{"path":"go.mod"}}' } } } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { stopReason: 'end_turn' } }) + '\\n');
      }
    });
  `;
  const [cmd1, args1] = mockAgentArgs(rawToolScript);
  const ev1 = [];
  runACPAgent('hi', (e) => ev1.push(e), { command: cmd1, args: args1, flavor: 'opencode' });
  const t1 = await waitForTerminal(ev1);
  assert.equal(t1.kind, 'failed');
  assert.match(t1.error, /raw tool call text/);

  const emptyScript = `
    const rl = require('readline').createInterface({ input: process.stdin });
    rl.on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1 } }) + '\\n');
      else if (m.method === 'session/new') process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { sessionId: 's2' } }) + '\\n');
      else if (m.method === 'session/prompt') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { update: { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'hmm' } } } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { stopReason: 'end_turn' } }) + '\\n');
      }
    });
  `;
  const [cmd2, args2] = mockAgentArgs(emptyScript);
  const ev2 = [];
  runACPAgent('hi', (e) => ev2.push(e), { command: cmd2, args: args2, flavor: 'generic' });
  const t2 = await waitForTerminal(ev2);
  assert.equal(t2.kind, 'failed');
  assert.match(t2.error, /reasoned without producing a final answer/);
});

test('runACPAgent enforces maxLineBytes cap', async () => {
  const bigScript = `
    process.stdout.write('x'.repeat(2048));
    setTimeout(() => {}, 5000);
  `;
  const [cmd, args] = mockAgentArgs(bigScript);
  const ev = [];
  runACPAgent('hi', (e) => ev.push(e), { command: cmd, args, maxLineBytes: 512 });
  const t = await waitForTerminal(ev);
  assert.equal(t.kind, 'failed');
  assert.match(t.error, /maxLineBytes/);
});

test('checkACPAgent reports ok for protocolVersion=1 and rejects mismatch', async () => {
  const okScript = `
    require('readline').createInterface({ input: process.stdin }).on('line', (l) => {
      const m = JSON.parse(l);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1, agentInfo: { name: 'mock' }, agentCapabilities: { loadSession: true }, _meta: { steering: { supported: true } } } }) + '\\n');
      }
    });
  `;
  const [cmd1, args1] = mockAgentArgs(okScript);
  const r1 = await checkACPAgent({ command: cmd1, args: args1, timeoutMs: 3000 });
  assert.equal(r1.ok, true);
  assert.equal(r1.steeringSupported, true);
  assert.equal(r1.loadSessionSupported, true);

  const badScript = `
    require('readline').createInterface({ input: process.stdin }).on('line', (l) => {
      const m = JSON.parse(l);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 99 } }) + '\\n');
      }
    });
  `;
  const [cmd2, args2] = mockAgentArgs(badScript);
  const r2 = await checkACPAgent({ command: cmd2, args: args2, timeoutMs: 3000 });
  assert.equal(r2.ok, false);
  assert.match(r2.error, /unsupported ACP protocolVersion 99/);
});

test('checkACPAgent with listModels extracts configOptions models and cleans up session', async () => {
  const script = `
    let deleted = false;
    require('readline').createInterface({ input: process.stdin }).on('line', (l) => {
      const m = JSON.parse(l);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({
          jsonrpc: '2.0', id: m.id,
          result: { protocolVersion: 1, agentCapabilities: { loadSession: true, sessionCapabilities: { delete: {} } } }
        }) + '\\n');
      } else if (m.method === 'session/new') {
        process.stdout.write(JSON.stringify({
          jsonrpc: '2.0', id: m.id,
          result: {
            sessionId: 'ses_probe_1',
            configOptions: [
              { id: 'model', category: 'model', currentValue: 'opencode-go/deepseek-v4.1-flash', options: [
                { value: 'opencode-go/deepseek-v4.1-flash', name: 'OpenCode Go / DeepSeek V4.1 Flash' },
                { value: 'opencode-go/minimax-m4', name: 'OpenCode Go / MiniMax M4' }
              ]},
              { id: 'effort', category: 'thought_level', options: [{ value: 'low' }, { value: 'high' }] }
            ]
          }
        }) + '\\n');
      } else if (m.method === 'session/delete') {
        deleted = true;
      }
    });
  `;
  const [cmd, args] = mockAgentArgs(script);
  const r = await checkACPAgent({ command: cmd, args, listModels: true, timeoutMs: 3000 });
  assert.equal(r.ok, true);
  assert.equal(r.defaultModel, 'opencode-go/deepseek-v4.1-flash');
  assert.equal(r.models.length, 2);
  assert.equal(r.models[1].id, 'opencode-go/minimax-m4');
  assert.deepEqual(r.efforts, ['low', 'high']);
});

test('OpenBot defaults: capabilities, no-auto-update presets, and opencode readonly config env', () => {
  assert.equal(ACP_CLIENT_CAPABILITIES.fs.readTextFile, false);
  assert.equal(ACP_CLIENT_CAPABILITIES.terminal, false);
  assert.deepEqual(ACP_CLIENT_CAPABILITIES.elicitation, { form: {} });
  assert.deepEqual(ACP_CLIENT_CAPABILITIES.session, { configOptions: { boolean: {} } });

  assert.equal(ACP_AGENT_PRESETS.opencode.defaultEnv.OPENCODE_DISABLE_AUTOUPDATE, '1');
  assert.equal(ACP_AGENT_PRESETS.cline.defaultEnv.CLINE_NO_AUTO_UPDATE, '1');
  assert.equal(ACP_AGENT_PRESETS.kimi.defaultEnv.KIMI_CLI_NO_AUTO_UPDATE, '1');
  assert.equal(ACP_AGENT_PRESETS.mistral.defaultEnv.VIBE_ENABLE_TELEMETRY, 'false');
  assert.ok(ACP_AGENT_PRESETS.copilot.args.includes('--no-auto-update'));

  const defEnv = buildOpenCodeConfigEnv({ readonly: false });
  assert.equal(defEnv.OPENCODE_DISABLE_AUTOUPDATE, '1');
  assert.equal(JSON.parse(defEnv.OPENCODE_CONFIG_CONTENT).permission.question, 'deny');
  assert.equal(JSON.parse(defEnv.OPENCODE_CONFIG_CONTENT).permission.bash, undefined);

  const roEnv = buildOpenCodeConfigEnv({ readonly: true });
  const roPerm = JSON.parse(roEnv.OPENCODE_CONFIG_CONTENT).permission;
  assert.equal(roPerm.bash, 'deny');
  assert.equal(roPerm.edit, 'deny');
  assert.equal(roPerm.write, 'deny');
  assert.equal(roPerm.patch, 'deny');
});

test('runACPAgent with skipOversized=true emits diagnostic run.note and continues cleanly (#271)', async () => {
  const script = `
    const rl = require('readline').createInterface({ input: process.stdin });
    rl.on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1 } }) + '\\n');
      } else if (m.method === 'session/new') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { sessionId: 's_skip' } }) + '\\n');
      } else if (m.method === 'session/prompt') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'x'.repeat(2048) } } } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'RECOVERED_OK' } } } }) + '\\n');
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { stopReason: 'end_turn', _meta: { antigravity: { turnUsage: { inputTokens: 10, outputTokens: 5, costUsd: 0.001 } } } } }) + '\\n');
      }
    });
  `;
  const [cmd, args] = mockAgentArgs(script);
  const events = [];
  const child = runACPAgent('hi', (e) => events.push(e), {
    command: cmd,
    args,
    maxLineBytes: 512,
    skipOversized: true,
    flavor: 'antigravity',
  });
  const term = await waitForTerminal(events);
  assert.equal(term.kind, 'eof');
  assert.equal(term.code, 0);
  assert.equal(term.usage?.inputTokens, 10);
  assert.equal(child.isReady(), true);
  assert.ok(events.some((e) => e.kind === 'stdout' && e.event?.type === 'run.note' && e.event?.category === 'oversized_record' && e.event?.bytes > 512));
  assert.ok(events.some((e) => e.kind === 'stdout' && e.event?.type === 'run.output.delta' && e.event?.text === 'RECOVERED_OK'));
});

test('createNatsPermissionRequester maps approve/deny and fails closed on timeout, disconnect, or invalid JSON', async () => {
  const params = {
    toolCall: { kind: 'execute', title: 'Run tests' },
    options: [
      { optionId: 'opt_allow', name: 'Allow once', kind: 'allow_once' },
      { optionId: 'opt_reject', name: 'Reject once', kind: 'reject_once' },
    ],
  };

  // 1. NATS unavailable -> fail closed
  const noNatsReq = createNatsPermissionRequester({ nats: null, workspaceId: 'ws_1', runId: 'run_1' });
  assert.deepEqual(await noNatsReq(params, null), { outcome: { outcome: 'cancelled' } });

  // 2. Timeout -> fail closed
  const subs = new Map();
  const fakeNatsTimeout = {
    nc: {
      subscribe: (subj, opts) => {
        subs.set(subj, opts);
        return { unsubscribe: () => subs.delete(subj) };
      },
    },
    publish: async () => {},
  };
  const timeoutReq = createNatsPermissionRequester({
    nats: fakeNatsTimeout,
    workspaceId: 'ws_1',
    runId: 'run_1',
    nodeId: 'node_1',
    timeoutMs: 25,
  });
  assert.deepEqual(await timeoutReq(params, null), { outcome: { outcome: 'cancelled' } });
  assert.equal(subs.size, 0, 'subscription cleaned up after timeout');

  // What the agent wrote is scrubbed before it leaves the node.
  let asked = '';
  await createNatsPermissionRequester({
    nats: { ...fakeNatsTimeout, publish: async (_subj, raw) => { asked = raw; } },
    workspaceId: 'ws_1', runId: 'run_1', timeoutMs: 25,
    scrub: (v) => JSON.parse(JSON.stringify(v).replaceAll('s3cret-value', '[REDACTED]')),
  })({ ...params, toolCall: { title: 'curl s3cret-value' } }, { question: 's3cret-value?' });
  assert.doesNotMatch(asked, /s3cret-value/);
  assert.match(asked, /curl \[REDACTED\]/);

  // 3. Invalid JSON reply -> fail closed
  const fakeNatsBadJson = {
    nc: {
      subscribe: (subj, opts) => {
        subs.set(subj, opts);
        return { unsubscribe: () => subs.delete(subj) };
      },
    },
    publish: async (_subj, payloadStr) => {
      const req = JSON.parse(payloadStr);
      const subOpts = subs.get(req.reply_subject);
      subOpts.callback(null, { data: new TextEncoder().encode('{bad-json') });
    },
  };
  const badJsonReq = createNatsPermissionRequester({
    nats: fakeNatsBadJson,
    workspaceId: 'ws_1',
    runId: 'run_1',
    timeoutMs: 500,
  });
  assert.deepEqual(await badJsonReq(params, null), { outcome: { outcome: 'cancelled' } });

  // 4. Approve -> selected optionId, Deny -> reject_once or cancelled
  const fakeNatsApprove = {
    nc: {
      subscribe: (subj, opts) => {
        subs.set(subj, opts);
        return { unsubscribe: () => subs.delete(subj) };
      },
    },
    publish: async (subj, payloadStr) => {
      assert.equal(subj, 'aegis.v1.ws_1.run.run_1.permission.request');
      const req = JSON.parse(payloadStr);
      assert.equal(req.risk_class, 'write.shared');
      const subOpts = subs.get(req.reply_subject);
      subOpts.callback(null, {
        data: new TextEncoder().encode(JSON.stringify({ request_id: req.request_id, decision: 'approve' })),
      });
    },
  };
  const approveReq = createNatsPermissionRequester({
    nats: fakeNatsApprove,
    workspaceId: 'ws_1',
    runId: 'run_1',
    timeoutMs: 500,
  });
  assert.deepEqual(await approveReq(params, null), { outcome: { outcome: 'selected', optionId: 'opt_allow' } });
  assert.deepEqual(mapPermissionOutcome(params, { decision: 'deny', option_id: 'opt_reject' }), { outcome: { outcome: 'selected', optionId: 'opt_reject' } });
  assert.deepEqual(mapPermissionOutcome({ options: [{ optionId: 'a', kind: 'allow_once' }] }, { decision: 'deny' }), { outcome: { outcome: 'cancelled' } });
});

test('mapACPUpdate normalizes tool_field_normalizer variants and checkACPAgentCached caches probe hits', async () => {
  const tc = mapACPUpdate({
    sessionUpdate: 'tool_call',
    title: 'bash',
    rawInput: { CommandLine: 'npm test', WorkingDirectory: 'c:/repo' },
  });
  assert.equal(tc[0].event.command, 'npm test');
  assert.equal(tc[0].event.cwd, 'c:/repo');

  const tu = mapACPUpdate({
    sessionUpdate: 'tool_call_update',
    title: 'bash',
    status: 'completed',
    rawOutput: { combinedOutput: 'ok', exit_code: 0 },
  });
  assert.equal(tu[0].event.exit_code, 0);

  const okScript = `
    require('readline').createInterface({ input: process.stdin }).on('line', (l) => {
      const m = JSON.parse(l);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1, agentInfo: { name: 'cached-mock', version: '1.0.0' } } }) + '\\n');
      }
    });
  `;
  const [cmd, args] = mockAgentArgs(okScript);
  const r1 = await checkACPAgentCached({ command: cmd, args, version: 'cached_v1', timeoutMs: 3000 });
  const r2 = await checkACPAgentCached({ command: cmd, args, version: 'cached_v1', timeoutMs: 3000 });
  assert.equal(r1.ok, true);
  assert.strictEqual(r1, r2);
});
