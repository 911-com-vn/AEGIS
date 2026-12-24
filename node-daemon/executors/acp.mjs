// node-daemon/executors/acp.mjs — Hardened ACP v1 JSON-RPC wire engine
// (F-learnings Task 11 + F17-Δ3 OpenBot-inspired flavor/resilience harness).
//
// Wire-compatible with `@agentclientprotocol/sdk` NDJSON (protocolVersion=1)
// with zero external deps:
//   - proper request/response correlation (no setTimeout / hard-coded ids)
//   - line-buffered NDJSON parser with `maxLineBytes` guard (4 MiB default)
//   - `initialize` -> `session/load` (fallback `session/new` on sessionNotFound)
//     -> `session/prompt`, forwarding `flavor.sessionMeta`
//   - `session/request_permission` fail-closed cancel + question normalization
//   - `_session/steering` live steer when `_meta.steering.supported === true`
//   - stall watchdogs, loop breaker, fake-success guards (text tool calls /
//     empty answer), stderr tail diagnostics, and process-group cleanup.

import { spawn as nodeSpawn } from 'node:child_process';
import {
  ACP_CLIENT_CAPABILITIES,
  ACP_PROTOCOL_VERSION,
  DEFAULT_MAX_LINE_BYTES,
  acpSessionSteers,
  createLoopGuard,
  killProcessGroup,
  normalizePermissionAsQuestion,
  resolveACPFlavor,
  resolveACPPreset,
} from './acp_flavors.mjs';

export {
  ACP_AGENT_PRESETS,
  ACP_CLIENT_CAPABILITIES,
  ACP_FLAVORS,
  ACP_PROTOCOL_VERSION,
  buildOpenCodeConfigEnv,
  checkACPAgent,
  createLoopGuard,
  extractACPModels,
  normalizePermissionAsQuestion,
  resolveACPFlavor,
  resolveACPPreset,
} from './acp_flavors.mjs';

/**
 * Translate one `session/update` notification into the daemon's `onAgentEvent`
 * contract. Pure — backwards-compatible with existing `acp_map_test.mjs`.
 */
export function mapACPUpdate(update, opts = {}) {
  if (!update) return [];
  const flavor = opts.flavor ? (typeof opts.flavor === 'string' ? resolveACPFlavor(opts.flavor) : opts.flavor) : null;
  const kind = update.sessionUpdate;

  if (kind === 'agent_message_chunk') {
    if (flavor) {
      const retry = flavor.classifyRetryUpdate?.(update);
      if (retry) {
        return [{
          kind: 'stdout',
          event: { type: 'run.note', detail: `retry attempt ${retry.attempt}: ${retry.cause}${retry.message ? ' — ' + retry.message : ''}` },
        }];
      }
    }
    const c = update.content ?? {};
    if (c.type === 'text') {
      return [{ kind: 'stdout', event: { type: 'run.output.delta', text: String(c.text ?? '') } }];
    }
    return [{ kind: 'stdout', event: { type: 'run.output.chunk', content: c } }];
  }

  if (kind === 'agent_thought_chunk') {
    const text = update.content?.type === 'text' ? String(update.content.text ?? '') : '';
    if (!text.trim()) return [];
    return [{ kind: 'stdout', event: { type: 'run.note', kind: 'thought', detail: text } }];
  }

  if (kind === 'tool_call') {
    return [{
      kind: 'stdout',
      event: {
        type: 'run.tool.invoked',
        tool_name: update.title ?? update.kind ?? 'tool',
        args_digest: 'acp',
        ...(update.toolCallId ? { tool_call_id: update.toolCallId } : {}),
        ...(update.status ? { status: update.status } : {}),
      },
    }];
  }

  if (kind === 'tool_call_update') {
    const plan = flavor?.extractPlan?.(update);
    if (plan) {
      return [{ kind: 'stdout', event: { type: 'run.note', kind: 'plan', detail: plan.map((s) => `[${s.status}] ${s.title}`).join(' · '), steps: plan } }];
    }
    if (update.status === 'failed' || update.status === 'completed') {
      return [{
        kind: 'stdout',
        event: {
          type: 'run.note',
          kind: 'tool_status',
          detail: `${update.title ?? update.toolCallId ?? 'tool'} -> ${update.status}`,
          status: update.status,
          ...(update.toolCallId ? { tool_call_id: update.toolCallId } : {}),
        },
      }];
    }
    return [];
  }

  if (kind === 'session_info_update' && flavor) {
    const retry = flavor.classifyRetryUpdate?.(update);
    if (retry) {
      return [{
        kind: 'stdout',
        event: { type: 'run.note', kind: 'retry', detail: `retry attempt ${retry.attempt}: ${retry.cause}${retry.message ? ' — ' + retry.message : ''}` },
      }];
    }
  }

  if (kind === 'plan' && Array.isArray(update.entries)) {
    const detail = update.entries
      .map((e) => `[${e?.status ?? 'pending'}] ${e?.content ?? e?.title ?? ''}`.trim())
      .join(' · ');
    if (detail) return [{ kind: 'stdout', event: { type: 'run.note', kind: 'plan', detail } }];
  }

  return [];
}

// F17-Δ18 #274: Safe stdin write handling destroyed/writable/EPIPE errors.
function sendJson(child, obj) {
  if (!child?.stdin || child.stdin.destroyed || child.stdin.writableEnded) return false;
  try {
    child.stdin.write(JSON.stringify(obj) + '\n', () => {});
    return true;
  } catch {
    return false;
  }
}

/**
 * Drive one ACP prompt turn end-to-end.
 * Returns the spawned child handle decorated with `steer(text)`, `cancel()`,
 * and `supportsSteering()`.
 */
export function runACPAgent(prompt, onAgentEvent, opts = {}) {
  const preset = opts.preset ? resolveACPPreset(opts.preset) : null;
  const cmd = opts.command ?? preset?.command ?? 'claude-code-acp';
  const args = opts.args ?? preset?.args ?? [];
  const cwd = opts.cwd ?? process.cwd();
  const flavor = resolveACPFlavor(opts.flavor ?? preset?.flavor ?? 'generic');
  const spawn = opts.spawn ?? nodeSpawn;
  const maxLineBytes = opts.maxLineBytes ?? DEFAULT_MAX_LINE_BYTES;
  const timeouts = { ...flavor.timeouts, ...(opts.timeouts ?? {}) };
  const loopGuard = opts.loopGuard === false ? null : createLoopGuard(opts.loopGuard ?? {});

  const child = spawn(cmd, args, {
    stdio: ['pipe', 'pipe', 'pipe'],
    env: { ...process.env, ...(preset?.defaultEnv ?? {}), ...(opts.env ?? {}) },
    detached: process.platform !== 'win32',
    windowsHide: true,
  });

  let nextId = 1;
  const pending = new Map();
  let sessionId = null;
  let steeringSupported = false;
  let settled = false;
  let stderrTail = '';
  let buf = '';
  let openTools = 0;
  let inCompaction = false;
  let firstUpdateSeen = false;
  let reasoned = false;
  let showedPlanOrCompaction = false;
  let answerText = '';
  let stallTimer = null;

  const clearStall = () => {
    if (stallTimer) {
      clearTimeout(stallTimer);
      stallTimer = null;
    }
  };

  const fail = (error) => {
    if (settled) return;
    settled = true;
    clearStall();
    const detail = stderrTail.trim() ? ` (stderr: ${stderrTail.trim().slice(-300)})` : '';
    onAgentEvent({ kind: 'failed', error: `${error}${detail}` });
    for (const [, p] of pending) p.reject(new Error(error));
    pending.clear();
    killProcessGroup(child, 1_000);
  };

  const complete = (code, extra = {}) => {
    if (settled) return;
    settled = true;
    clearStall();
    onAgentEvent({ kind: 'eof', code, ...extra });
    killProcessGroup(child, 1_000);
  };

  const armStallWatchdog = () => {
    clearStall();
    if (settled) return;
    let ms;
    let label;
    if (!firstUpdateSeen) {
      ms = timeouts.firstUpdateMs;
      label = 'first update';
    } else if (inCompaction) {
      ms = timeouts.compactionStallMs;
      label = 'compaction';
    } else if (openTools > 0) {
      ms = timeouts.openToolStallMs;
      label = 'open tool call';
    } else {
      ms = timeouts.turnStallMs;
      label = 'turn progress';
    }
    if (!ms || ms <= 0) return;
    stallTimer = setTimeout(() => {
      fail(`acp: timed out waiting for ${label} after ${ms}ms (flavor=${flavor.id})`);
    }, ms);
    if (typeof stallTimer.unref === 'function') stallTimer.unref();
  };

  const request = (method, params) =>
    new Promise((resolve, reject) => {
      const id = nextId++;
      pending.set(id, { resolve, reject, method });
      if (!sendJson(child, { jsonrpc: '2.0', id, method, params })) {
        pending.delete(id);
        reject(new Error(`failed to write ${method} to agent stdin`));
      }
    });

  const handleServerRequest = async (msg) => {
    if (msg.method === 'session/request_permission') {
      const question = normalizePermissionAsQuestion(msg.params);
      if (question) {
        onAgentEvent({ kind: 'stdout', event: { type: 'run.question.asked', ...question } });
      } else {
        onAgentEvent({
          kind: 'stdout',
          event: {
            type: 'run.note',
            kind: 'permission',
            detail: `permission requested: ${msg.params?.toolCall?.title ?? 'tool'}`,
          },
        });
      }
      if (typeof opts.onPermission === 'function') {
        try {
          const outcome = await opts.onPermission(msg.params, question);
          sendJson(child, { jsonrpc: '2.0', id: msg.id, result: outcome ?? { outcome: { outcome: 'cancelled' } } });
          return;
        } catch {
          // Fall through to fail-closed cancellation.
        }
      }
      // Fail-closed default: never auto-approve mutating or unreviewed calls.
      sendJson(child, { jsonrpc: '2.0', id: msg.id, result: { outcome: { outcome: 'cancelled' } } });
      return;
    }
    sendJson(child, {
      jsonrpc: '2.0',
      id: msg.id,
      error: { code: -32601, message: `Method not implemented: ${msg.method}` },
    });
  };

  const handleNotification = (msg) => {
    if (msg.method === 'session/update') {
      firstUpdateSeen = true;
      armStallWatchdog();
      const update = msg.params?.update;
      if (!update) return;

      if (update.sessionUpdate === 'agent_message_chunk' && update.content?.type === 'text') {
        answerText += String(update.content.text ?? '');
      } else if (update.sessionUpdate === 'agent_thought_chunk') {
        reasoned = true;
      } else if (update.sessionUpdate === 'plan') {
        showedPlanOrCompaction = true;
      } else if (update.sessionUpdate === 'tool_call') {
        if (update.status === 'in_progress' || update.status === 'pending' || !update.status) openTools += 1;
        if (loopGuard) {
          const check = loopGuard.recordTool({
            key: update.title ?? update.kind ?? update.toolCallId,
            failed: update.status === 'failed',
          });
          if (check.tripped) {
            fail(`acp: ${check.reason}`);
            return;
          }
        }
      } else if (update.sessionUpdate === 'tool_call_update') {
        if (update.status === 'completed' || update.status === 'failed') {
          openTools = Math.max(0, openTools - 1);
          if (loopGuard) {
            const check = loopGuard.recordTool({
              key: update.title ?? update.kind ?? update.toolCallId,
              failed: update.status === 'failed',
            });
            if (check.tripped) {
              fail(`acp: ${check.reason}`);
              return;
            }
          }
        }
        if (flavor.extractPlan?.(update)) showedPlanOrCompaction = true;
      } else if (update.sessionUpdate === 'session_info_update' && update._meta?.compaction) {
        inCompaction = update._meta.compaction === 'running';
        showedPlanOrCompaction = true;
        armStallWatchdog();
      }

      for (const ev of mapACPUpdate(update, { flavor })) onAgentEvent(ev);
      return;
    }

    if (flavor.childSessionUpdates && msg.method === 'opencode/session/child_update') {
      firstUpdateSeen = true;
      armStallWatchdog();
      const childUpdate = msg.params?.update ?? msg.params;
      onAgentEvent({
        kind: 'stdout',
        event: {
          type: 'run.note',
          kind: 'subagent_update',
          detail: typeof childUpdate?.title === 'string' ? childUpdate.title : 'subagent activity',
          session_id: msg.params?.childSessionId ?? msg.params?.sessionId ?? null,
        },
      });
    }
  };

  child.stdout.on('data', (chunk) => {
    buf += chunk.toString('utf8');
    if (Buffer.byteLength(buf, 'utf8') > maxLineBytes && !buf.includes('\n')) {
      fail(`acp: stdout line exceeded maxLineBytes (${maxLineBytes})`);
      return;
    }
    let nl;
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      if (!line) continue;
      if (Buffer.byteLength(line, 'utf8') > maxLineBytes) {
        if (opts.skipOversized) {
          onEvent?.({ type: 'diagnostic', category: 'oversized_record', bytes: Buffer.byteLength(line, 'utf8') });
          continue;
        }
        fail(`acp: stdout line exceeded maxLineBytes (${maxLineBytes})`);
        return;
      }
      let msg;
      try { msg = JSON.parse(line); } catch { continue; }
      if (!msg || typeof msg !== 'object') continue;

      if (msg.id !== undefined && msg.method === undefined) {
        const entry = pending.get(msg.id);
        if (entry) {
          pending.delete(msg.id);
          if (msg.error) entry.reject(msg.error);
          else entry.resolve(msg.result);
        }
        continue;
      }
      if (msg.id !== undefined && typeof msg.method === 'string') {
        void handleServerRequest(msg);
        continue;
      }
      if (typeof msg.method === 'string') {
        handleNotification(msg);
      }
    }
  });

  child.stderr?.on('data', (chunk) => {
    stderrTail = (stderrTail + chunk.toString('utf8')).slice(-4096);
  });

  child.on('error', (err) => fail(`acp: spawn error: ${err?.message ?? String(err)}`));
  child.on('exit', (code, sig) => {
    if (!settled) {
      fail(`acp: agent exited before stopReason (code=${code}, signal=${sig})`);
    }
  });

  const start = async () => {
    try {
      const initResult = await request('initialize', {
        protocolVersion: ACP_PROTOCOL_VERSION,
        clientCapabilities: ACP_CLIENT_CAPABILITIES,
        clientInfo: { name: 'aegis-daemon', version: '1.0.0' },
      });
      if (initResult?.protocolVersion !== ACP_PROTOCOL_VERSION) {
        fail(`acp: unsupported protocolVersion ${initResult?.protocolVersion} (expected ${ACP_PROTOCOL_VERSION})`);
        return;
      }
      steeringSupported = acpSessionSteers(initResult);
      const canLoad = Boolean(initResult?.agentCapabilities?.loadSession);

      const meta = flavor.sessionMeta ? { _meta: flavor.sessionMeta } : {};
      let sessionSetup = null;
      if (opts.sessionId && canLoad) {
        try {
          sessionSetup = await request('session/load', {
            sessionId: opts.sessionId,
            cwd,
            mcpServers: opts.mcpServers ?? [],
            ...meta,
          });
          sessionId = sessionSetup?.sessionId ?? opts.sessionId;
        } catch (loadErr) {
          if (!flavor.sessionNotFound?.(loadErr, opts.sessionId)) throw loadErr;
          sessionSetup = await request('session/new', { cwd, mcpServers: opts.mcpServers ?? [], ...meta });
          sessionId = sessionSetup?.sessionId ?? null;
        }
      } else {
        sessionSetup = await request('session/new', { cwd, mcpServers: opts.mcpServers ?? [], ...meta });
        sessionId = sessionSetup?.sessionId ?? null;
      }
      if (!sessionId) {
        fail('acp: agent did not return a sessionId');
        return;
      }

      const configOptions = Array.isArray(sessionSetup?.configOptions) ? sessionSetup.configOptions : [];
      const modelConfigId = flavor.modelConfigId || 'model';
      const modelOpt = configOptions.find((c) => c?.id === modelConfigId || c?.category === 'model');
      let activeModel = typeof modelOpt?.currentValue === 'string' ? modelOpt.currentValue : '';
      const requestedModel = typeof opts.model === 'string' ? opts.model.trim() : '';
      if (requestedModel) {
        const setRes = await request('session/set_config_option', {
          sessionId,
          configId: modelOpt?.id || modelConfigId,
          value: requestedModel,
        });
        const updatedOpts = Array.isArray(setRes?.configOptions) ? setRes.configOptions : [];
        const updatedModel = updatedOpts.find((c) => c?.id === (modelOpt?.id || modelConfigId) || c?.category === 'model');
        activeModel = typeof updatedModel?.currentValue === 'string' ? updatedModel.currentValue : requestedModel;
      }

      onAgentEvent({
        kind: 'stdout',
        event: {
          type: 'run.note',
          kind: 'init',
          detail: `acp session ready (flavor=${flavor.id}, steering=${steeringSupported}${activeModel ? ', model=' + activeModel : ''}, session=${sessionId})`,
          ...(activeModel ? { model: activeModel } : {}),
        },
      });

      const text = opts.promptText ?? String(prompt ?? '');
      armStallWatchdog();
      const result = await request('session/prompt', {
        sessionId,
        prompt: [{ type: 'text', text }],
      });
      clearStall();

      const stopReason = result?.stopReason;
      if (stopReason === 'end_turn') {
        const textToolErr = flavor.textToolCallFailure?.(answerText);
        if (textToolErr) {
          fail(`acp: ${textToolErr}`);
          return;
        }
        const emptyErr = flavor.emptyAnswerFailure?.({
          reasoned,
          answered: answerText.trim().length > 0,
          showedPlanOrCompaction,
        });
        if (emptyErr && opts.allowEmptyAnswer !== true) {
          fail(`acp: ${emptyErr}`);
          return;
        }
        complete(0, result?.usage ? { usage: result.usage } : {});
      } else if (stopReason === 'cancelled') {
        complete(130);
      } else {
        fail(`acp: ended with stopReason=${stopReason ?? 'unknown'}`);
      }
    } catch (err) {
      fail(`acp: ${err?.message ?? String(err)}`);
    }
  };

  void start();

  child.supportsSteering = () => steeringSupported;
  child.steer = async (text) => {
    if (!steeringSupported || !sessionId) {
      throw new Error('acp: session steering is not supported by this agent');
    }
    const res = await request('_session/steering', {
      sessionId,
      prompt: [{ type: 'text', text: String(text ?? '') }],
    });
    if (res?.outcome === 'promptRequired') {
      throw new Error('acp: turn changed before steering could be delivered');
    }
    return res;
  };
  child.cancel = () => {
    if (sessionId) {
      sendJson(child, { jsonrpc: '2.0', method: 'session/cancel', params: { sessionId } });
    }
    if (flavor.cancelLocallyThenResume) killProcessGroup(child, 500);
  };

  return child;
}
