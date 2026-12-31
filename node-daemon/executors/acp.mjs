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
import { randomBytes } from 'node:crypto';
import {
  ACP_CLIENT_CAPABILITIES,
  ACP_PROTOCOL_VERSION,
  DEFAULT_MAX_LINE_BYTES,
  acpSessionSteers,
  checkACPAgent,
  createLoopGuard,
  killProcessGroup,
  normalizePermissionAsQuestion,
  resolveACPFlavor,
  resolveACPPreset,
} from './acp_flavors.mjs';
import { normalizeToolInput, normalizeToolOutput } from './tool_field_normalizer.mjs';
import { parseAgyTranscriptRetryLine } from '../agy_retry_observer.mjs';
import { extractAgyTurnUsage } from '../agy_turn_usage.mjs';
import { runToolHookFailOpen } from '../interceptors/tool_hook_gate.mjs';
import { buildEscalatingStopSteps, withControlTimeout } from '../arch_p0_wave_k.mjs';
import { isBootstrapReady } from '../arch_p1_wave_m.mjs';
import { createCapabilityProbeCache } from '../concurrency_wave_i.mjs';
import { warnIfCursorHeadlessMcpDisabled } from '../system_wave_e.mjs';
import { withReplay } from '../session_replay.mjs';
import { createRunResourceLedger, emitPhaseEvent } from './acp_lifecycle.mjs';
import {
  createACPToolFailureAdvisor,
  evaluateACPProofGate,
  readGitDiffStatSafe,
  selectDynamicACPConfig,
  triageACPPermissionRisk,
} from './acp_decision_middleware.mjs';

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

const acpProbeCache = createCapabilityProbeCache({ ttlMs: 60_000 });

export async function checkACPAgentCached(opts = {}) {
  const key = `${opts.command ?? ''}:${(opts.args ?? []).join(' ')}:${Boolean(opts.listModels)}`;
  const versionKey = String(opts.version ?? 'default');
  const hit = acpProbeCache.get(key, versionKey);
  if (hit) return hit;
  const res = await checkACPAgent(opts);
  if (res?.ok) {
    acpProbeCache.set(key, res.agentInfo?.version ? String(res.agentInfo.version) : versionKey, res);
    if (res.agentInfo?.version) acpProbeCache.set(key, versionKey, res);
  }
  return res;
}

export const DEFAULT_ACP_PERMISSION_TIMEOUT_MS = 120_000;

export function mapPermissionOutcome(params, reply) {
  const cancelled = { outcome: { outcome: 'cancelled' } };
  if (!reply || typeof reply !== 'object') return cancelled;
  const options = Array.isArray(params?.options) ? params.options : [];
  const decision = String(reply.decision ?? '').trim().toLowerCase();
  const reqOptionId = typeof reply.option_id === 'string' ? reply.option_id.trim() : '';

  if (decision === 'approve') {
    if (reqOptionId) {
      const matched = options.find(
        (o) => String(o?.optionId ?? '') === reqOptionId && o?.kind !== 'reject_once' && o?.kind !== 'reject_always',
      );
      if (matched?.optionId) return { outcome: { outcome: 'selected', optionId: String(matched.optionId) } };
    }
    const allowOnce = options.find((o) => o?.kind === 'allow_once' && o?.optionId);
    if (allowOnce) return { outcome: { outcome: 'selected', optionId: String(allowOnce.optionId) } };
    return cancelled;
  }

  if (decision === 'deny') {
    if (reqOptionId) {
      const matched = options.find((o) => String(o?.optionId ?? '') === reqOptionId && o?.kind === 'reject_once');
      if (matched?.optionId) return { outcome: { outcome: 'selected', optionId: String(matched.optionId) } };
    }
    const rejectOnce = options.find((o) => o?.kind === 'reject_once' && o?.optionId);
    if (rejectOnce) return { outcome: { outcome: 'selected', optionId: String(rejectOnce.optionId) } };
    return cancelled;
  }

  return cancelled;
}

function permissionRiskClass(params) {
  const kind = String(params?.toolCall?.kind ?? '').trim().toLowerCase();
  if (kind === 'delete') return 'destructive';
  if (kind === 'execute' || kind === 'edit' || kind === 'move') return 'write.shared';
  if (kind === 'read' || kind === 'search' || kind === 'fetch') return 'read';
  return 'write.isolated';
}

export function createNatsPermissionRequester({
  nats,
  workspaceId,
  runId,
  nodeId,
  principalId = '',
  decisionClient = null,
  timeoutMs = Number(process.env.AEGIS_ACP_PERMISSION_TIMEOUT_MS) || DEFAULT_ACP_PERMISSION_TIMEOUT_MS,
  makeId = () => randomBytes(12).toString('hex'),
  log = () => {},
  scrub = (v) => v,
} = {}) {
  const effectiveTimeout = Number.isFinite(Number(timeoutMs)) && Number(timeoutMs) > 0
    ? Number(timeoutMs)
    : DEFAULT_ACP_PERMISSION_TIMEOUT_MS;

  return async (params, question) => {
    const cancelled = { outcome: { outcome: 'cancelled' } };
    if (!nats?.nc?.subscribe || !nats?.publish || !workspaceId || !runId) {
      return cancelled;
    }

    const requestId = `perm_${makeId()}`;
    const replySubject = `aegis.v1.${workspaceId}.run.${runId}.permission.reply.${requestId}`;
    const requestSubject = `aegis.v1.${workspaceId}.run.${runId}.permission.request`;

    let riskClass = permissionRiskClass(params);
    let decisionTriage = null;
    if (decisionClient?.enabled) {
      try {
        const tri = await triageACPPermissionRisk({ decisionClient, params });
        if (tri) {
          decisionTriage = tri;
          // Additive escalation only: Decision 2 can raise risk to destructive, never lower it.
          if (tri.riskLevel === 'destructive') {
            riskClass = 'destructive';
          } else if (tri.riskLevel === 'high' && riskClass === 'read') {
            riskClass = 'write.shared';
          }
        }
      } catch {
        // Fail-open on triage error; deterministic riskClass still holds.
      }
    }

    return await new Promise((resolve) => {
      let settled = false;
      let sub = null;
      let timer = null;

      const finish = (outcome) => {
        if (settled) return;
        settled = true;
        if (timer) clearTimeout(timer);
        try { sub?.unsubscribe?.(); } catch {}
        resolve(outcome);
      };

      timer = setTimeout(() => {
        log(`aegis-node: ACP permission ${requestId} timed out after ${effectiveTimeout}ms; failing closed`);
        finish(cancelled);
      }, effectiveTimeout);
      if (typeof timer.unref === 'function') timer.unref();

      try {
        sub = nats.nc.subscribe(replySubject, {
          max: 1,
          callback: (err, msg) => {
            if (err) {
              finish(cancelled);
              return;
            }
            try {
              const raw = msg?.data instanceof Uint8Array
                ? new TextDecoder().decode(msg.data)
                : String(msg?.data ?? '');
              const parsed = JSON.parse(raw);
              finish(mapPermissionOutcome(params, parsed));
            } catch {
              finish(cancelled);
            }
          },
        });
      } catch {
        finish(cancelled);
        return;
      }

      const payload = {
        request_id: requestId,
        run_id: runId,
        workspace_id: workspaceId,
        node_id: nodeId || '',
        principal_id: principalId || '',
        tool_title: scrub(String(params?.toolCall?.title ?? 'tool')),
        tool_kind: scrub(String(params?.toolCall?.kind ?? 'other')),
        risk_class: riskClass,
        ...(decisionTriage ? { decision_triage: decisionTriage } : {}),
        question: scrub(question ?? null),
        options: scrub(Array.isArray(params?.options) ? params.options : []),
        reply_subject: replySubject,
        timeout_ms: effectiveTimeout,
      };

      Promise.resolve(nats.publish(requestSubject, JSON.stringify(payload))).catch((err) => {
        log(`aegis-node: ACP permission publish failed: ${err?.message ?? err}`);
        finish(cancelled);
      });
    });
  };
}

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
    const normIn = update.rawInput ? normalizeToolInput(update.rawInput) : null;
    return [{
      kind: 'stdout',
      event: {
        type: 'run.tool.invoked',
        tool_name: update.title ?? update.kind ?? 'tool',
        args_digest: 'acp',
        ...(update.toolCallId ? { tool_call_id: update.toolCallId } : {}),
        ...(update.status ? { status: update.status } : {}),
        ...(normIn?.command ? { command: normIn.command } : {}),
        ...(normIn?.cwd ? { cwd: normIn.cwd } : {}),
      },
    }];
  }

  if (kind === 'tool_call_update') {
    const normIn = update.rawInput ? normalizeToolInput(update.rawInput) : undefined;
    const normOut = update.rawOutput ? normalizeToolOutput(update.rawOutput) : undefined;
    const normalizedUpdate = (normIn || normOut)
      ? { ...update, ...(normIn ? { rawInput: normIn } : {}), ...(normOut ? { rawOutput: normOut } : {}) }
      : update;
    const plan = flavor?.extractPlan?.(normalizedUpdate);
    if (plan) {
      return [{ kind: 'stdout', event: { type: 'run.note', kind: 'plan', detail: plan.map((s) => `[${s.status}] ${s.title}`).join(' · '), steps: plan } }];
    }
    if (update.status === 'failed' || update.status === 'completed') {
      const output = typeof normOut?.stdout === 'string' ? normOut.stdout
        : (Array.isArray(update.content) ? update.content : []).map((c) => c?.content?.text).filter((t) => typeof t === 'string').join('\n');
      return [{
        kind: 'stdout',
        event: {
          type: 'run.note',
          kind: 'tool_status',
          detail: `${update.title ?? update.toolCallId ?? 'tool'} -> ${update.status}`,
          status: update.status,
          ...(update.toolCallId ? { tool_call_id: update.toolCallId } : {}),
          ...(normOut?.exitCode !== undefined ? { exit_code: normOut.exitCode } : {}),
          ...(output ? { output } : {}),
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

  const ledger = opts.ledger ?? createRunResourceLedger();
  const onPhaseEvent = opts.onPhaseEvent ?? null;
  const startupAt = Date.now();
  let turnStartedAt = 0;
  ledger.acquire('acp_runtime', {
    close: () => killProcessGroup(child, 1_000),
  });
  if (opts.resources && typeof opts.resources === 'object') {
    for (const slot of ['staged_runtime', 'control_bridge', 'agent_bridge', 'managed_home', 'staging_lease']) {
      if (opts.resources[slot]) ledger.acquire(slot, opts.resources[slot]);
    }
  }

  let nextId = 1;
  const pending = new Map();
  let sessionId = null;
  let steeringSupported = false;
  let bootstrapStage = 'init';
  let settled = false;
  let stderrTail = '';
  let stderrLineBuf = '';
  let buf = '';
  let oversizedSkipping = false;
  let oversizedBytes = 0;
  let openTools = 0;
  let inCompaction = false;
  let firstUpdateSeen = false;
  let reasoned = false;
  let showedPlanOrCompaction = false;
  let answerText = '';
  let stallTimer = null;
  const toolFailureAdvisor = opts.decisionClient?.enabled
    ? createACPToolFailureAdvisor({ decisionClient: opts.decisionClient })
    : null;

  const clearStall = () => {
    if (stallTimer) {
      clearTimeout(stallTimer);
      stallTimer = null;
    }
  };

  const settleAndEmit = (cause, emitTerminal) => {
    const settleStart = Date.now();
    void ledger.settle({
      cause,
      hasUnrevokedRunToken: opts.hasUnrevokedRunToken !== false,
      deferStagingLease: true,
    }).then((report) => {
      emitPhaseEvent(onPhaseEvent, {
        phase: 'settlement',
        durationMs: Date.now() - settleStart,
        outcome: report?.errors?.length === 0 ? 'ok' : 'failed',
      });
      try {
        emitTerminal();
      } finally {
        void ledger.releaseStagingLease();
      }
    });
  };

  const fail = (error) => {
    if (settled) return;
    settled = true;
    clearStall();
    if (turnStartedAt > 0) {
      emitPhaseEvent(onPhaseEvent, { phase: 'turn', durationMs: Date.now() - turnStartedAt, outcome: 'failed' });
    } else {
      emitPhaseEvent(onPhaseEvent, { phase: 'startup', durationMs: Date.now() - startupAt, outcome: 'failed' });
    }
    const detail = stderrTail.trim() ? ` (stderr: ${stderrTail.trim().slice(-300)})` : '';
    for (const [, p] of pending) p.reject(new Error(error));
    pending.clear();
    settleAndEmit('failed', () => {
      onAgentEvent({ kind: 'failed', error: `${error}${detail}` });
    });
  };

  const complete = (code, extra = {}) => {
    if (settled) return;
    settled = true;
    clearStall();
    if (turnStartedAt > 0) {
      emitPhaseEvent(onPhaseEvent, {
        phase: 'turn',
        durationMs: Date.now() - turnStartedAt,
        outcome: code === 0 ? 'ok' : 'failed',
      });
    }
    settleAndEmit(code === 0 ? 'completed' : 'cancelled', () => {
      onAgentEvent({ kind: 'eof', code, ...extra });
    });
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
          if (toolFailureAdvisor) {
            void toolFailureAdvisor.onToolUpdate(update).then(async (advice) => {
              if (!advice || settled) return;
              onAgentEvent({
                kind: 'stdout',
                event: {
                  type: 'run.note',
                  kind: 'decision2',
                  op: 'node_triage_failure',
                  action: advice.action,
                  category: advice.category,
                  confidence: advice.confidence,
                  detail: advice.action === 'abort' ? advice.reason : advice.message,
                },
              });
              if (advice.action === 'abort') {
                fail(`acp: ${advice.reason}`);
              } else if (advice.action === 'steer' && steeringSupported && sessionId) {
                try {
                  await child.steer(advice.message);
                } catch {
                  // Ignore steering race if turn already finished.
                }
              }
            }).catch(() => {});
          }
        }
        if (flavor.extractPlan?.(update)) showedPlanOrCompaction = true;
      } else if (update.sessionUpdate === 'session_info_update' && update._meta?.compaction) {
        inCompaction = update._meta.compaction === 'running';
        showedPlanOrCompaction = true;
        armStallWatchdog();
      }

      for (const ev of mapACPUpdate(update, { flavor })) onAgentEvent(ev);
      if (typeof opts.onToolHook === 'function' && (update.sessionUpdate === 'tool_call' || update.sessionUpdate === 'tool_call_update')) {
        void runToolHookFailOpen(() => opts.onToolHook(update));
      }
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
    const chunkStr = chunk.toString('utf8');
    if (oversizedSkipping) {
      const nlIdx = chunkStr.indexOf('\n');
      if (nlIdx < 0) {
        oversizedBytes += Buffer.byteLength(chunkStr, 'utf8');
        return;
      }
      oversizedBytes += Buffer.byteLength(chunkStr.slice(0, nlIdx), 'utf8');
      onAgentEvent({
        kind: 'stdout',
        event: {
          type: 'run.note',
          kind: 'diagnostic',
          category: 'oversized_record',
          bytes: oversizedBytes,
        },
      });
      oversizedSkipping = false;
      oversizedBytes = 0;
      buf = chunkStr.slice(nlIdx + 1);
    } else {
      buf += chunkStr;
      if (!buf.includes('\n') && Buffer.byteLength(buf, 'utf8') > maxLineBytes) {
        if (opts.skipOversized) {
          oversizedSkipping = true;
          oversizedBytes = Buffer.byteLength(buf, 'utf8');
          buf = '';
          return;
        }
        fail(`acp: stdout line exceeded maxLineBytes (${maxLineBytes})`);
        return;
      }
    }
    let nl;
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      if (!line) continue;
      if (Buffer.byteLength(line, 'utf8') > maxLineBytes) {
        if (opts.skipOversized) {
          onAgentEvent({
            kind: 'stdout',
            event: {
              type: 'run.note',
              kind: 'diagnostic',
              category: 'oversized_record',
              bytes: Buffer.byteLength(line, 'utf8'),
            },
          });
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
    if (buf && Buffer.byteLength(buf, 'utf8') > maxLineBytes) {
      if (opts.skipOversized) {
        oversizedSkipping = true;
        oversizedBytes = Buffer.byteLength(buf, 'utf8');
        buf = '';
      } else {
        fail(`acp: stdout line exceeded maxLineBytes (${maxLineBytes})`);
      }
    }
  });

  child.stderr?.on('data', (chunk) => {
    const text = chunk.toString('utf8');
    stderrTail = (stderrTail + text).slice(-4096);
    if (flavor.id === 'antigravity') {
      stderrLineBuf += text;
      let idx;
      while ((idx = stderrLineBuf.indexOf('\n')) >= 0) {
        const l = stderrLineBuf.slice(0, idx).trim();
        stderrLineBuf = stderrLineBuf.slice(idx + 1);
        if (!l) continue;
        const retryHit = parseAgyTranscriptRetryLine({ message: l });
        if (retryHit) {
          onAgentEvent({
            kind: 'stdout',
            event: {
              type: 'run.note',
              kind: 'retry',
              attempt: retryHit.attempt,
              detail: retryHit.message,
            },
          });
        }
      }
    }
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
      let loaded = false;
      if (opts.sessionId && canLoad && !opts.sessionStale) {
        try {
          sessionSetup = await request('session/load', {
            sessionId: opts.sessionId,
            cwd,
            mcpServers: opts.mcpServers ?? [],
            ...meta,
          });
          sessionId = sessionSetup?.sessionId ?? opts.sessionId;
          loaded = true;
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
      } else if (opts.decisionClient?.enabled) {
        const dyn = await selectDynamicACPConfig({
          decisionClient: opts.decisionClient,
          prompt: opts.promptText ?? String(prompt ?? ''),
          sessionSetup,
          requestedModel: '',
          flavorModelConfigId: modelConfigId,
          ...(opts.dynamicTier !== undefined ? { enabled: Boolean(opts.dynamicTier) } : {}),
        });
        if (dyn) {
          if (dyn.modelValue) {
            try {
              const setRes = await request('session/set_config_option', {
                sessionId,
                configId: dyn.modelConfigId,
                value: dyn.modelValue,
              });
              const updatedOpts = Array.isArray(setRes?.configOptions) ? setRes.configOptions : [];
              const updatedModel = updatedOpts.find((c) => c?.id === dyn.modelConfigId || c?.category === 'model');
              activeModel = typeof updatedModel?.currentValue === 'string' ? updatedModel.currentValue : dyn.modelValue;
            } catch {}
          }
          if (dyn.effortValue && dyn.effortConfigId) {
            try {
              await request('session/set_config_option', {
                sessionId,
                configId: dyn.effortConfigId,
                value: dyn.effortValue,
              });
            } catch {}
          }
          onAgentEvent({
            kind: 'stdout',
            event: {
              type: 'run.note',
              kind: 'decision2',
              op: 'acp_model_tier',
              tier: dyn.tier,
              confidence: dyn.confidence,
              detail: `ACP dynamic tier=${dyn.tier} (conf=${dyn.confidence.toFixed(2)}${dyn.modelValue ? ', model=' + dyn.modelValue : ''}${dyn.effortValue ? ', effort=' + dyn.effortValue : ''})`,
            },
          });
        }
      }

      bootstrapStage = 'ready';
      const cursorWarn = warnIfCursorHeadlessMcpDisabled({
        engine: opts.preset || flavor.id,
        headless: true,
        mcpCount: Array.isArray(opts.mcpServers) ? opts.mcpServers.length : 0,
      });
      if (cursorWarn) {
        onAgentEvent({
          kind: 'stdout',
          event: {
            type: 'run.note',
            kind: 'diagnostic',
            category: cursorWarn,
            detail: 'Cursor headless mode disables MCP server discovery',
          },
        });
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

      const replay = loaded ? '' : (opts.replay ?? '');
      if (replay) opts.onReplay?.('the agent could not load the session');
      const text = withReplay(replay, opts.promptText ?? String(prompt ?? ''));
      emitPhaseEvent(onPhaseEvent, {
        phase: 'startup',
        durationMs: Date.now() - startupAt,
        outcome: 'ok',
      });
      turnStartedAt = Date.now();
      let proofRetriesUsed = 0;
      let nextPromptText = text;
      let result = null;
      while (true) {
        armStallWatchdog();
        result = await request('session/prompt', {
          sessionId,
          prompt: [{ type: 'text', text: nextPromptText }],
        });
        clearStall();
        if (result?.stopReason !== 'end_turn' || !opts.decisionClient?.enabled) {
          break;
        }
        const diffStat = typeof opts.getDiffStat === 'function'
          ? await opts.getDiffStat(cwd)
          : readGitDiffStatSafe(cwd);
        const gate = await evaluateACPProofGate({
          decisionClient: opts.decisionClient,
          ...(opts.proofGate !== undefined ? { enabled: Boolean(opts.proofGate) } : {}),
          stage: opts.decisionStage || '',
          taskSummary: opts.decisionTaskSummary || '',
          diffStat,
          answerText,
          retriesUsed: proofRetriesUsed,
        });
        if (!gate) break;
        proofRetriesUsed += 1;
        onAgentEvent({
          kind: 'stdout',
          event: {
            type: 'run.note',
            kind: 'decision2',
            op: 'node_proof_gate',
            reason: gate.reason,
            confidence: gate.confidence,
            detail: `Hot-cache proof gate triggered follow-up (${gate.reason}, conf=${gate.confidence.toFixed(2)})`,
          },
        });
        answerText = '';
        nextPromptText = gate.followupPrompt;
      }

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
        const agyUsage = extractAgyTurnUsage(result?._meta);
        const usage = result?.usage ?? agyUsage;
        complete(0, usage ? { usage } : {});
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

  child.isReady = () => isBootstrapReady(bootstrapStage);
  child.supportsSteering = () => steeringSupported;
  child.steer = async (text) => {
    if (!steeringSupported || !sessionId) {
      throw new Error('acp: session steering is not supported by this agent');
    }
    const res = await withControlTimeout(
      request('_session/steering', {
        sessionId,
        prompt: [{ type: 'text', text: String(text ?? '') }],
      }),
      opts.controlTimeoutMs ?? 5_000,
      'acp.steer',
    );
    if (res?.outcome === 'promptRequired') {
      throw new Error('acp: turn changed before steering could be delivered');
    }
    return res;
  };
  child.cancel = () => {
    if (sessionId) {
      sendJson(child, { jsonrpc: '2.0', method: 'session/cancel', params: { sessionId } });
    }
    if (flavor.cancelLocallyThenResume) {
      const steps = buildEscalatingStopSteps(500);
      killProcessGroup(child, steps[0]?.waitMs ?? 500);
    }
    return Boolean(sessionId || flavor.cancelLocallyThenResume);
  };

  return child;
}
