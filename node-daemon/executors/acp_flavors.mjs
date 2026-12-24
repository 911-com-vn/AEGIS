// node-daemon/executors/acp_flavors.mjs — Data-driven ACP flavor & preset
// registry + resilience guards (F17-Δ3, adapted from openbot-hub/openbot).
//
// Keeps a single ACP JSON-RPC runtime (`executors/acp.mjs`) while isolating
// per-agent quirks (OpenCode, Antigravity/AGY, Claude-ACP, custom CLIs) into
// pure, testable flavor descriptors. Zero external dependencies so node-daemon
// stays offline-safe and preserves R6 `engine_matrix.mjs` Go parity.

import { spawn as nodeSpawn } from 'node:child_process';

export const ACP_PROTOCOL_VERSION = 1;
export const DEFAULT_MAX_LINE_BYTES = 4 * 1024 * 1024; // 4 MiB NDJSON cap
export const MAX_DISCOVERED_MODELS = 128;

/**
 * Default ACP client capabilities (adapted from OpenBot `acp-client.ts`):
 * keep client-side fs/terminal disabled so agents stay inside their own
 * sandbox while enabling elicitation forms and boolean config options.
 */
export const ACP_CLIENT_CAPABILITIES = Object.freeze({
  fs: Object.freeze({ readTextFile: false, writeTextFile: false }),
  terminal: false,
  elicitation: Object.freeze({ form: Object.freeze({}) }),
  session: Object.freeze({ configOptions: Object.freeze({ boolean: Object.freeze({}) }) }),
});

/**
 * Build OpenCode headless env defaults (adapted from OpenBot
 * `opencode-agent-defaults.ts`): disables auto-update and injects permission
 * denies via `OPENCODE_CONFIG_CONTENT`. When `readonly` is true, mutating
 * tools (`bash`, `shell`, `edit`, `write`, `patch`) are denied as well.
 */
export function buildOpenCodeConfigEnv({ readonly = false } = {}) {
  const permission = {
    question: 'deny',
    opencode_list_mcp_resources: 'deny',
    opencode_read_mcp_resource: 'deny',
    ...(readonly ? { bash: 'deny', shell: 'deny', edit: 'deny', write: 'deny', patch: 'deny' } : {}),
  };
  return {
    OPENCODE_DISABLE_AUTOUPDATE: '1',
    OPENCODE_CONFIG_CONTENT: JSON.stringify({ permission }),
  };
}

/**
 * Extract model list, default model, and reasoning effort options from an ACP
 * `session/new` result (`configOptions` per ACP spec, falling back to legacy
 * `models.availableModels`).
 */
export function extractACPModels(sessionResult) {
  const models = [];
  const efforts = [];
  let defaultModel = '';
  const seen = new Set();
  const pushModel = (id, name) => {
    const cleanId = String(id ?? '').trim();
    if (!cleanId || seen.has(cleanId) || models.length >= MAX_DISCOVERED_MODELS) return;
    seen.add(cleanId);
    models.push({
      id: cleanId.slice(0, 128),
      name: String(name || cleanId).trim().slice(0, 160),
    });
  };

  const configOptions = Array.isArray(sessionResult?.configOptions) ? sessionResult.configOptions : [];
  const modelOpt = configOptions.find((c) => c?.id === 'model' || c?.category === 'model');
  if (modelOpt && typeof modelOpt === 'object') {
    if (typeof modelOpt.currentValue === 'string') defaultModel = modelOpt.currentValue.trim();
    if (Array.isArray(modelOpt.options)) {
      for (const opt of modelOpt.options) {
        if (opt && typeof opt === 'object') pushModel(opt.value ?? opt.id, opt.name ?? opt.label ?? opt.value);
      }
    }
  }

  // Legacy ACP fallback: result.models.{currentModelId, availableModels}
  if (models.length === 0 && isRecord(sessionResult?.models)) {
    if (!defaultModel && typeof sessionResult.models.currentModelId === 'string') {
      defaultModel = sessionResult.models.currentModelId.trim();
    }
    const avail = Array.isArray(sessionResult.models.availableModels) ? sessionResult.models.availableModels : [];
    for (const m of avail) {
      if (m && typeof m === 'object') pushModel(m.modelId ?? m.id ?? m.value, m.name ?? m.modelId ?? m.id);
    }
  }

  const effortOpt = configOptions.find((c) => c?.category === 'thought_level');
  if (effortOpt && Array.isArray(effortOpt.options)) {
    for (const opt of effortOpt.options) {
      const val = typeof opt?.value === 'string' ? opt.value.trim() : '';
      if (val && !efforts.includes(val)) efforts.push(val);
    }
  }

  return { models, defaultModel, efforts };
}

const TOOL_KINDS_WITH_EFFECTS = new Set(['execute', 'edit', 'delete', 'move']);

const TEXT_TOOL_CALL_TAG = String.raw`(?:[\w.-]+:|[|｜]DSML[|｜])?(?:function_calls?|tool_calls?|invoke|execute)`;
const TEXT_TOOL_CALL_ENDING = new RegExp(
  String.raw`</${TEXT_TOOL_CALL_TAG}>\s*$|<${TEXT_TOOL_CALL_TAG}(?:\s[^>]*)?/>\s*$`,
  'iu',
);
const JSON_FENCE = /^```(?:json)?\s*([\s\S]*?)\s*```$/u;

const GEMINI_SDK_FAILURE = /\bAntigravity SDK error processing prompt for session (\S+)/u;
const GEMINI_RETRY_NOTICE = /^\n?⚠ API error \(attempt (\d+)\): /u;
const GEMINI_EMPTY_OUTPUT = /^\s*(?:⚠ )?Agent execution terminated due to error\.?\s*$/u;

function isRecord(v) {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v);
}

/**
 * Detect leaked bare JSON tool calls (`{"name":"...","arguments":{...}}`)
 * emitted as assistant text instead of a real ACP tool_call.
 */
export function isJsonToolCall(answer) {
  const trimmed = String(answer ?? '').trim();
  const body = JSON_FENCE.exec(trimmed)?.[1]?.trim() ?? trimmed;
  if (!body.startsWith('{')) return false;
  let call;
  try {
    call = JSON.parse(body);
  } catch {
    return false;
  }
  if (!isRecord(call) || Object.keys(call).length !== 2) return false;
  const name = 'function' in call ? call.function : call.name;
  return (
    typeof name === 'string' &&
    name.trim() !== '' &&
    (isRecord(call.arguments) || typeof call.arguments === 'string')
  );
}

export function isTextToolCall(answer) {
  const s = String(answer ?? '');
  return TEXT_TOOL_CALL_ENDING.test(s) || isJsonToolCall(s);
}

function normalizePlanStep(item) {
  if (!isRecord(item)) return null;
  const title = typeof item.content === 'string'
    ? item.content
    : typeof item.title === 'string'
      ? item.title
      : '';
  if (!title.trim()) return null;
  return {
    title: title.trim(),
    status: typeof item.status === 'string' ? item.status : 'pending',
  };
}

function extractStepsFromArray(arr) {
  if (!Array.isArray(arr)) return null;
  const steps = arr.map(normalizePlanStep).filter(Boolean);
  return steps.length > 0 ? steps : null;
}

/**
 * Built-in CLI launch presets for ACP-compatible coding agents
 * (mirrors OpenBot `packages/contracts/src/acp-agent-presets.ts` plus
 * OpenCode, Antigravity/AGY, and claude-code-acp).
 */
export const ACP_AGENT_PRESETS = Object.freeze({
  claude_acp: Object.freeze({
    id: 'claude_acp',
    name: 'Claude Code (ACP)',
    command: 'claude-code-acp',
    args: Object.freeze([]),
    defaultEnv: Object.freeze({}),
    flavor: 'claude_acp',
  }),
  opencode: Object.freeze({
    id: 'opencode',
    name: 'OpenCode',
    command: 'opencode',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({ OPENCODE_DISABLE_AUTOUPDATE: '1' }),
    flavor: 'opencode',
  }),
  antigravity: Object.freeze({
    id: 'antigravity',
    name: 'Antigravity (AGY)',
    command: 'agy',
    args: Object.freeze(['acp', '--stdio', '--disable-telemetry']),
    defaultEnv: Object.freeze({}),
    flavor: 'antigravity',
  }),
  cline: Object.freeze({
    id: 'cline',
    name: 'Cline',
    command: 'cline',
    args: Object.freeze(['--acp']),
    defaultEnv: Object.freeze({ CLINE_SESSION_BACKEND_MODE: 'local', CLINE_NO_AUTO_UPDATE: '1' }),
    flavor: 'generic',
  }),
  kimi: Object.freeze({
    id: 'kimi',
    name: 'Kimi CLI',
    command: 'kimi',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({ KIMI_CLI_NO_AUTO_UPDATE: '1' }),
    flavor: 'generic',
  }),
  copilot: Object.freeze({
    id: 'copilot',
    name: 'GitHub Copilot CLI',
    command: 'copilot',
    args: Object.freeze(['--acp', '--no-auto-update']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  mistral: Object.freeze({
    id: 'mistral',
    name: 'Mistral Vibe',
    command: 'vibe',
    args: Object.freeze([]),
    defaultEnv: Object.freeze({ VIBE_ENABLE_TELEMETRY: 'false', VIBE_EXPERIMENTAL_ENABLE_MODEL_CATALOG: 'true' }),
    flavor: 'generic',
  }),
  devin: Object.freeze({
    id: 'devin',
    name: 'Devin CLI',
    command: 'devin',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  hermes: Object.freeze({
    id: 'hermes',
    name: 'Hermes',
    command: 'hermes',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  goose: Object.freeze({
    id: 'goose',
    name: 'Goose',
    command: 'goose',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  qwen: Object.freeze({
    id: 'qwen',
    name: 'Qwen Code',
    command: 'qwen',
    args: Object.freeze(['--acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  omp: Object.freeze({
    id: 'omp',
    name: 'Oh My Pi',
    command: 'omp',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
  kiro: Object.freeze({
    id: 'kiro',
    name: 'Kiro CLI',
    command: 'kiro-cli',
    args: Object.freeze(['acp']),
    defaultEnv: Object.freeze({}),
    flavor: 'generic',
  }),
});

const DEFAULT_TIMEOUTS = Object.freeze({
  firstUpdateMs: 3 * 60_000,
  turnStallMs: 5 * 60_000,
  openToolStallMs: 30 * 60_000,
  compactionStallMs: 60 * 60_000,
});

function genericSessionNotFound(err) {
  if (!err || typeof err !== 'object') return false;
  const code = err.code;
  const msg = String(err.message ?? '').toLowerCase();
  return (code === -32002 || code === -32602) && msg.includes('session') && msg.includes('not found');
}

/**
 * Flavor registry isolating per-agent wire quirks from `runACPAgent`.
 */
export const ACP_FLAVORS = Object.freeze({
  generic: Object.freeze({
    id: 'generic',
    timeouts: DEFAULT_TIMEOUTS,
    childSessionUpdates: false,
    cancelLocallyThenResume: false,
    steerByPromptSince: null,
    sessionMeta: null,
    sessionNotFound: genericSessionNotFound,
    classifyRetryUpdate: () => null,
    extractPlan: () => null,
    textToolCallFailure: (answer) =>
      isTextToolCall(answer) ? 'model emitted raw tool call text instead of invoking tool' : null,
    emptyAnswerFailure: ({ reasoned, answered, showedPlanOrCompaction }) =>
      !answered && !showedPlanOrCompaction
        ? reasoned
          ? 'agent reasoned without producing a final answer'
          : 'agent returned an empty answer'
        : null,
  }),

  claude_acp: Object.freeze({
    id: 'claude_acp',
    timeouts: DEFAULT_TIMEOUTS,
    childSessionUpdates: false,
    cancelLocallyThenResume: false,
    steerByPromptSince: null,
    sessionMeta: null,
    sessionNotFound: genericSessionNotFound,
    classifyRetryUpdate: () => null,
    extractPlan: () => null,
    textToolCallFailure: (answer) =>
      isTextToolCall(answer) ? 'claude-acp emitted raw tool call text instead of invoking tool' : null,
    emptyAnswerFailure: ({ reasoned, answered, showedPlanOrCompaction }) =>
      !answered && !showedPlanOrCompaction
        ? reasoned
          ? 'claude-acp reasoned without producing a final answer'
          : 'claude-acp returned an empty answer'
        : null,
  }),

  opencode: Object.freeze({
    id: 'opencode',
    timeouts: Object.freeze({
      firstUpdateMs: 5 * 60_000,
      turnStallMs: 5 * 60_000,
      openToolStallMs: 30 * 60_000,
      compactionStallMs: 60 * 60_000,
    }),
    childSessionUpdates: true,
    cancelLocallyThenResume: false,
    steerByPromptSince: null,
    sessionMeta: null,
    sessionNotFound: (err, sessionId) => {
      if (!err || err.code !== -32602) return false;
      const data = isRecord(err.data) ? err.data : null;
      if (!data || data.sessionId !== sessionId) return false;
      return (
        err.message === `Invalid params: session not found: ${sessionId}` ||
        (typeof data.cwd === 'string' &&
          err.message === `Invalid params: session ${sessionId} does not belong to cwd: ${data.cwd}`)
      );
    },
    classifyRetryUpdate: (update) => {
      if (update?.sessionUpdate !== 'session_info_update' || !isRecord(update._meta)) return null;
      const retry = update._meta['opencode/retry'];
      if (!isRecord(retry) || typeof retry.attempt !== 'number') return null;
      const errType = isRecord(retry.error) ? String(retry.error.type ?? 'retry') : 'retry';
      const errMsg = isRecord(retry.error) ? String(retry.error.message ?? '') : '';
      return { attempt: Math.max(1, retry.attempt), cause: errType, message: errMsg };
    },
    extractPlan: (update) => {
      if (!update || update.status !== 'completed') return null;
      const title = String(update.title ?? update.name ?? '').toLowerCase();
      if (title !== 'todowrite') return null;
      const out = update.rawOutput;
      if (Array.isArray(out)) return extractStepsFromArray(out);
      if (isRecord(out) && Array.isArray(out.todos)) return extractStepsFromArray(out.todos);
      return null;
    },
    textToolCallFailure: (answer) =>
      isTextToolCall(answer) ? 'opencode emitted raw tool call text instead of invoking tool' : null,
    emptyAnswerFailure: ({ reasoned, answered, showedPlanOrCompaction }) =>
      !answered && !showedPlanOrCompaction
        ? reasoned
          ? 'opencode reasoned without producing a final answer'
          : 'opencode returned an empty answer'
        : null,
  }),

  antigravity: Object.freeze({
    id: 'antigravity',
    timeouts: Object.freeze({
      firstUpdateMs: 3 * 60_000,
      turnStallMs: 15 * 60_000,
      openToolStallMs: 30 * 60_000,
      compactionStallMs: 60 * 60_000,
    }),
    childSessionUpdates: false,
    cancelLocallyThenResume: true,
    steerByPromptSince: '1.5.0',
    sessionMeta: Object.freeze({
      antigravity: Object.freeze({
        disabledTools: Object.freeze(['schedule', 'run_workflow']),
      }),
    }),
    sessionNotFound: (err, sessionId) => {
      if (!err || typeof err !== 'object') return false;
      const msg = String(err.message ?? '');
      if (err.code === -32603 && msg.startsWith(`Failed to read session ${sessionId};`)) return true;
      if (err.code === -32602 && msg === `Session not found: ${sessionId}`) return true;
      const data = isRecord(err.data) ? err.data : null;
      if (!data) return false;
      if (err.code === -32603) return data.details === `Session not found: ${sessionId}`;
      return err.code === -32002 && (data.sessionId === sessionId || data.uri === `session ${sessionId}`);
    },
    classifyRetryUpdate: (update) => {
      if (update?.sessionUpdate !== 'agent_message_chunk') return null;
      const text = update.content?.type === 'text' ? String(update.content.text ?? '') : '';
      const m = GEMINI_RETRY_NOTICE.exec(text);
      if (!m) return null;
      return { attempt: Number(m[1]), cause: 'api_error', message: text.trim().slice(0, 200) };
    },
    extractPlan: (update) => {
      if (!update || update.status !== 'completed') return null;
      const title = String(update.title ?? update.name ?? '');
      if (!/^(?:Run(?:ning)? )?update_steps$/u.test(title)) return null;
      const input = update.rawInput;
      if (isRecord(input) && Array.isArray(input.steps)) return extractStepsFromArray(input.steps);
      return null;
    },
    textToolCallFailure: (answer) => {
      if (GEMINI_SDK_FAILURE.test(String(answer ?? ''))) return 'antigravity SDK error in assistant reply';
      if (GEMINI_EMPTY_OUTPUT.test(String(answer ?? ''))) return 'antigravity execution terminated due to error';
      return isTextToolCall(answer) ? 'antigravity emitted raw tool call text instead of invoking tool' : null;
    },
    emptyAnswerFailure: ({ reasoned, answered, showedPlanOrCompaction }) =>
      !answered && !showedPlanOrCompaction
        ? reasoned
          ? 'antigravity reasoned without producing a final answer'
          : 'antigravity returned an empty answer'
        : null,
  }),
});

export function resolveACPFlavor(name) {
  const key = String(name ?? '').trim().toLowerCase();
  return ACP_FLAVORS[key] ?? ACP_FLAVORS.generic;
}

export function resolveACPPreset(name) {
  const key = String(name ?? '').trim().toLowerCase();
  return ACP_AGENT_PRESETS[key] ?? null;
}

export function acpSessionSteers(initResult) {
  const steering = isRecord(initResult?._meta) ? initResult._meta.steering : null;
  return isRecord(steering) && steering.supported === true;
}

/**
 * Adapted from OpenBot `acp-permission-question.ts`:
 * When an ACP `requestPermission` carries >=2 `allow_once` options on a
 * non-mutating tool and has a `rawInput.question`, surface it as an
 * interactive question rather than a plain destructive approval.
 */
export function normalizePermissionAsQuestion(params) {
  if (!isRecord(params)) return null;
  const toolCall = isRecord(params.toolCall) ? params.toolCall : null;
  const options = Array.isArray(params.options) ? params.options : [];
  if (!toolCall || options.length < 2) return null;
  if (options.some((opt) => !isRecord(opt) || opt.kind !== 'allow_once')) return null;
  const kind = String(toolCall.kind ?? '').toLowerCase();
  if (TOOL_KINDS_WITH_EFFECTS.has(kind)) return null;
  const rawInput = isRecord(toolCall.rawInput) ? toolCall.rawInput : null;
  const question = typeof rawInput?.question === 'string' ? rawInput.question.trim() : '';
  if (!question) return null;
  return {
    question: question.slice(0, 500),
    title: typeof toolCall.title === 'string' ? toolCall.title.trim().slice(0, 120) : '',
    options: options.map((o) => ({
      optionId: String(o.optionId ?? ''),
      label: String(o.name ?? o.optionId ?? '').slice(0, 120),
    })),
  };
}

/**
 * Loop breaker adapted from OpenBot `acp-client.ts`:
 * trips on `maxToolFailures` consecutive failed tool calls OR
 * `maxRepeatedSteps` identical/cyclic tool-step signatures.
 */
export function createLoopGuard({
  maxToolFailures = 5,
  maxRepeatedSteps = 8,
  cycleLen = 3,
} = {}) {
  let consecutiveFailures = 0;
  const recentKeys = [];

  return {
    recordTool({ key, failed = false }) {
      if (failed) {
        consecutiveFailures += 1;
        if (maxToolFailures > 0 && consecutiveFailures >= maxToolFailures) {
          return {
            tripped: true,
            reason: `tool loop stopped after ${consecutiveFailures} consecutive tool failures`,
          };
        }
      } else {
        consecutiveFailures = 0;
      }

      if (key) {
        recentKeys.push(String(key));
        const maxKeep = Math.max(maxRepeatedSteps * 2, cycleLen * 4);
        if (recentKeys.length > maxKeep) recentKeys.shift();

        // Check repeated single step or repeating cycle of length 1..cycleLen.
        if (maxRepeatedSteps > 0 && recentKeys.length >= maxRepeatedSteps) {
          const tail = recentKeys.slice(-maxRepeatedSteps);
          if (tail.every((k) => k === tail[0])) {
            return {
              tripped: true,
              reason: `repeated step stopped (${tail[0]} repeated ${maxRepeatedSteps} times)`,
            };
          }
        }
        const cycleWindow = cycleLen * 3;
        if (cycleLen >= 2 && recentKeys.length >= cycleWindow) {
          const tail = recentKeys.slice(-cycleWindow);
          const p = tail.slice(0, cycleLen);
          const matchesAll = tail.every((v, i) => v === p[i % cycleLen]);
          if (matchesAll && new Set(p).size > 1) {
            return {
              tripped: true,
              reason: `repeated step cycle stopped (cycleLen=${cycleLen})`,
            };
          }
        }
      }
      return { tripped: false, reason: '' };
    },
    reset() {
      consecutiveFailures = 0;
      recentKeys.length = 0;
    },
  };
}

/**
 * Kill a spawned process (and its POSIX process group when detached).
 */
export function killProcessGroup(child, graceMs = 2_000) {
  if (!child || child.exitCode !== null) return;
  const pid = child.pid;
  const send = (sig) => {
    try {
      if (process.platform !== 'win32' && typeof pid === 'number') {
        process.kill(-pid, sig);
      } else {
        child.kill(sig);
      }
    } catch {
      try { child.kill(sig); } catch { /* already exited */ }
    }
  };
  send('SIGTERM');
  const timer = setTimeout(() => send('SIGKILL'), graceMs);
  if (typeof timer.unref === 'function') timer.unref();
}

/**
 * Probe an ACP binary with an `initialize` handshake before advertising it
 * (adapted from OpenBot `acp-agent-check.ts`).
 */
export async function checkACPAgent({
  command,
  args = [],
  env = process.env,
  cwd = process.cwd(),
  timeoutMs = 15_000,
  maxLineBytes = DEFAULT_MAX_LINE_BYTES,
  listModels = false,
  spawn = nodeSpawn,
} = {}) {
  if (!command) return { ok: false, error: 'command is required', stderrTail: '' };

  return await new Promise((resolve) => {
    let settled = false;
    let stderrTail = '';
    let buf = '';
    let child;
    let initSummary = null;
    const finish = (res) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (child) killProcessGroup(child, 500);
      resolve({ ...res, stderrTail: stderrTail.trim() });
    };

    const timer = setTimeout(
      () => finish({ ok: false, error: `acp probe timed out after ${timeoutMs}ms` }),
      timeoutMs,
    );

    try {
      child = spawn(command, args, {
        cwd,
        env,
        stdio: ['pipe', 'pipe', 'pipe'],
        detached: process.platform !== 'win32',
        windowsHide: true,
      });
    } catch (err) {
      finish({ ok: false, error: `spawn failed: ${err?.message ?? String(err)}` });
      return;
    }

    child.stderr?.on('data', (chunk) => {
      stderrTail = (stderrTail + chunk.toString('utf8')).slice(-4096);
    });
    child.on('error', (err) => finish({ ok: false, error: `process error: ${err?.message ?? String(err)}` }));
    child.on('exit', (code, sig) => {
      if (!settled) {
        if (initSummary) {
          finish({ ...initSummary, models: [], defaultModel: '', efforts: [] });
        } else {
          finish({ ok: false, error: `acp agent exited before initialize response (code=${code}, signal=${sig})` });
        }
      }
    });
    child.stdout?.on('data', (chunk) => {
      buf += chunk.toString('utf8');
      if (Buffer.byteLength(buf, 'utf8') > maxLineBytes && !buf.includes('\n')) {
        finish({ ok: false, error: `acp probe line exceeded ${maxLineBytes} bytes` });
        return;
      }
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        if (!line) continue;
        let msg;
        try { msg = JSON.parse(line); } catch { continue; }
        if (msg.id === 1) {
          if (msg.error) {
            finish({ ok: false, error: `initialize error: ${msg.error.message ?? 'unknown'}` });
            return;
          }
          const res = msg.result ?? {};
          if (res.protocolVersion !== ACP_PROTOCOL_VERSION) {
            finish({
              ok: false,
              protocolVersion: res.protocolVersion,
              error: `unsupported ACP protocolVersion ${res.protocolVersion} (expected ${ACP_PROTOCOL_VERSION})`,
            });
            return;
          }
          initSummary = {
            ok: true,
            protocolVersion: res.protocolVersion,
            agentInfo: res.agentInfo ?? null,
            capabilities: res.agentCapabilities ?? {},
            steeringSupported: acpSessionSteers(res),
            loadSessionSupported: Boolean(res.agentCapabilities?.loadSession),
          };
          if (!listModels) {
            finish(initSummary);
            return;
          }
          try {
            child.stdin.write(JSON.stringify({
              jsonrpc: '2.0',
              id: 2,
              method: 'session/new',
              params: { cwd, mcpServers: [] },
            }) + '\n');
          } catch {
            finish({ ...initSummary, models: [], defaultModel: '', efforts: [] });
          }
          continue;
        }
        if (msg.id === 2 && initSummary) {
          if (msg.error) {
            finish({ ...initSummary, models: [], defaultModel: '', efforts: [], modelsError: msg.error.message ?? 'session/new failed' });
            return;
          }
          const sessionId = msg.result?.sessionId;
          const extracted = extractACPModels(msg.result);
          if (sessionId && initSummary.capabilities?.sessionCapabilities?.delete) {
            try {
              child.stdin.write(JSON.stringify({
                jsonrpc: '2.0',
                id: 3,
                method: 'session/delete',
                params: { sessionId },
              }) + '\n');
            } catch { /* best-effort cleanup */ }
          }
          finish({ ...initSummary, ...extracted });
          return;
        }
      }
    });

    const req = {
      jsonrpc: '2.0',
      id: 1,
      method: 'initialize',
      params: {
        protocolVersion: ACP_PROTOCOL_VERSION,
        clientCapabilities: ACP_CLIENT_CAPABILITIES,
        clientInfo: { name: 'aegis-daemon', version: '1.0.0' },
      },
    };
    try {
      child.stdin.write(JSON.stringify(req) + '\n');
    } catch (err) {
      finish({ ok: false, error: `stdin write failed: ${err?.message ?? String(err)}` });
    }
  });
}
