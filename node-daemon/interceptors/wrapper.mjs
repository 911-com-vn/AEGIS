// node-daemon/interceptors/wrapper.mjs — Wrapper interceptor (arch §14)
//
// Strategy: spawn the engine as a child process (no env-var hook exists
// for closed CLIs). Parse its stdout as JSONL TurnEvent lines. Other lines
// are passed through as raw stdout events.
//
// Only interceptor shipped in F1. Proxy: `proxy.mjs`. Hook: `hook.mjs`. Factory: `select.mjs`.

import { randomBytes } from 'node:crypto';
import { scrubDeep } from '../secret_scrub.mjs';

// Crockford-base32 ULID alphabet (excludes I, L, O, U)
const ULID_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

function ulid() {
  // 26-char Crockford base32: 10 timestamp chars + 16 random chars
  let ts = Date.now();
  let tsStr = '';
  for (let i = 0; i < 10; i++) {
    tsStr = ULID_ALPHABET[ts % 32] + tsStr;
    ts = Math.floor(ts / 32);
  }
  let rand = '';
  while (rand.length < 16) {
    const bytes = randomBytes(16);
    for (const b of bytes) {
      rand += ULID_ALPHABET[b % 32];
      if (rand.length === 16) break;
    }
  }
  return tsStr + rand;
}

/**
 * @typedef {Object} TurnEvent
 * @property {string} turn_id
 * @property {string} run_id
 * @property {string} task_id
 * @property {string} workspace_id
 * @property {string} engine
 * @property {'request'|'response'} direction
 * @property {Array<{role: string, content: string}>} messages
 * @property {string[]} files_touched
 * @property {{in: number, out: number}} [tokens]
 * @property {boolean} can_inject
 */

/**
 * Parse a single JSONL line into a TurnEvent. Returns null on parse error.
 * @param {string} line
 * @returns {TurnEvent | null}
 */
export function parseTurnEvent(line) {
  try {
    const obj = JSON.parse(line);
    if (typeof obj !== 'object' || obj === null) return null;
    if (typeof obj.engine !== 'string') return null;
    return obj;
  } catch {
    return null;
  }
}

/**
 * The type under which an event of an engine is passed on. An engine may not say
 * how its run ended: the daemon does, and vouches for what the last event holds.
 * @param {object} ev
 */
export function engineEventType(ev) {
  const type = typeof ev?.type === 'string' ? ev.type : '';
  return type.startsWith('run.') && !/^run\.(completed|finished|failed|orphaned|cancelled)$/i.test(type) ? type : 'stdout';
}

/** An event for the gateway. What the daemon knows wins over what an engine wrote. */
export function runEnvelope(own, payload) {
  return { ...payload, ...own };
}

function resultText(content) {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content)) return JSON.stringify(content ?? '');
  // An image is of no use as text, and it is large.
  return content.map((c) => (typeof c?.text === 'string' ? c.text : `[${c?.type ?? 'content'}]`)).join('\n');
}

function summarizeToolInput(input) {
  if (!input || typeof input !== 'object') return '';
  const path = input.file_path || input.path || input.pattern || input.command || input.query || input.url;
  if (typeof path === 'string' && path.trim()) {
    return path.length > 200 ? path.slice(0, 200) + '…' : path;
  }
  try {
    const s = JSON.stringify(input);
    return s.length > 200 ? s.slice(0, 200) + '…' : s;
  } catch {
    return '';
  }
}

/** Input tokens of a finished call, split by how the prompt cache served them. */
function promptTokens(usage) {
  if (!usage || typeof usage !== 'object') return undefined;
  const count = (n) => (Number.isSafeInteger(n) && n > 0 ? n : 0);
  return {
    uncached: count(usage.input_tokens),
    cache_read: count(usage.cache_read_input_tokens),
    cache_write: count(usage.cache_creation_input_tokens),
  };
}

/**
 * Parse one JSONL line from `claude -p --output-format stream-json --verbose`
 * into zero or more normalized live-stream items for SSE fan-out.
 * Returns null when the line is not a recognized Claude stream-json record.
 * @param {string} line
 * @returns {Array<object> | null}
 */
export function parseClaudeStreamLine(line, scrub = (text) => text) {
  let obj;
  try {
    obj = JSON.parse(line);
  } catch {
    return null;
  }
  if (!obj || typeof obj !== 'object' || typeof obj.type !== 'string') return null;

  if (obj.type === 'system' && obj.subtype === 'init') {
    const model = obj.model || 'unknown';
    const toolsCount = Array.isArray(obj.tools) ? obj.tools.length : 0;
    return [{
      kind: 'note',
      detail: `session init (model=${model}, tools=${toolsCount}, session=${obj.session_id || '—'})`,
    }];
  }

  if (obj.type === 'assistant' && Array.isArray(obj.message?.content)) {
    const out = [];
    for (const block of obj.message.content) {
      if (!block || typeof block !== 'object') continue;
      if (block.type === 'tool_use' && typeof block.name === 'string') {
        out.push({
          kind: 'tool_use',
          tool: block.name,
          input: summarizeToolInput(scrubDeep(block.input, scrub)),
        });
      } else if (block.type === 'text' && typeof block.text === 'string' && block.text.trim()) {
        out.push({
          kind: 'delta',
          text: block.text,
        });
      }
    }
    return out;
  }

  if (obj.type === 'user' && Array.isArray(obj.message?.content)) {
    const out = [];
    for (const block of obj.message.content) {
      if (block?.type !== 'tool_result') continue;
      const msg = scrub(resultText(block.content));
      if (block.is_error) {
        out.push({
          kind: 'note',
          detail: `tool_result error: ${msg.slice(0, 240)}`,
        });
      }
      if (msg) out.push({ kind: 'tool_result', output: msg, is_error: block.is_error === true });
    }
    return out;
  }

  if (obj.type === 'result') {
    const parts = [];
    if (typeof obj.num_turns === 'number') parts.push(`turns=${obj.num_turns}`);
    if (typeof obj.duration_ms === 'number') parts.push(`duration=${(obj.duration_ms / 1000).toFixed(1)}s`);
    if (typeof obj.total_cost_usd === 'number') parts.push(`cost=$${obj.total_cost_usd.toFixed(4)}`);
    if (obj.is_error) parts.push('error=true');
    const out = [{
      kind: 'note',
      detail: `claude finished (${parts.join(', ') || obj.subtype || 'done'})`,
      cost_usd: obj.total_cost_usd,
      duration_ms: obj.duration_ms,
      num_turns: obj.num_turns,
      prompt_tokens: promptTokens(obj.usage),
    }];
    if (typeof obj.result === 'string' && obj.result.trim()) {
      out.push({ kind: 'result_text', text: obj.result });
    }
    return out;
  }

  return [];
}

/**
 * Construct a new TurnEvent with a fresh ULID turn_id.
 */
export function newTurnEvent({ runId, taskId, workspaceId, engine, direction }) {
  return {
    turn_id: 'trn_' + ulid(),
    run_id: runId,
    task_id: taskId,
    workspace_id: workspaceId,
    engine,
    direction,
    messages: [],
    files_touched: [],
    can_inject: false,
  };
}

/**
 * Spawn an engine child and return a readable stream of normalized events.
 * Caller is responsible for the child lifecycle.
 *
 * @param {object} child  Node child_process with stdout pipe
 * @param {function(event: object): void} onEvent  Called for each event
 */
export function streamWrapperEvents(child, onEvent) {
  let buf = '';
  child.stdout.on('data', (chunk) => {
    buf += chunk.toString('utf8');
    let nl;
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl);
      buf = buf.slice(nl + 1);
      const ev = parseTurnEvent(line);
      if (ev) onEvent({ kind: 'turn_event', event: ev });
      else if (line) onEvent({ kind: 'raw_stdout', line });
    }
  });
  child.stdout.on('end', () => {
    // Flush any remaining partial line that did not have a trailing newline.
    if (buf.length > 0) {
      const ev = parseTurnEvent(buf);
      if (ev) onEvent({ kind: 'turn_event', event: ev });
      else onEvent({ kind: 'raw_stdout', line: buf });
      buf = '';
    }
    onEvent({ kind: 'eof' });
  });
  child.stdout.on('error', (err) => {
    onEvent({ kind: 'error', error: err.message });
  });
}

/**
 * Resolve once the child process has actually exited.
 *
 * `streamWrapperEvents` reports `eof` when stdout closes, which says nothing
 * about WHY the process ended — a container that Docker refused to start and an
 * agent that exited 1 both look like a closed stdout. `run_recovery.mjs` needs
 * the exit code, the signal, and whether any output was produced at all, so
 * this watcher supplies exactly those.
 *
 * Safe to call alongside streamWrapperEvents: this only listens for process
 * lifecycle events and never consumes the streams.
 *
 * @param {object} child  Node child_process handle
 * When docker itself refuses to start the container, what it says about that is
 * not output of the agent; it is returned as dockerError.
 *
 * @returns {Promise<{code: number|null, signal: string|null, spawnError: string|null, sawOutput: boolean, dockerError?: string}>}
 */
export function watchChild(child) {
  return new Promise((resolve) => {
    let sawOutput = false;
    let settled = false;
    const done = (v) => {
      if (settled) return;
      settled = true;
      resolve(v);
    };
    // A spawn failure (docker binary missing) can happen before any stream
    // exists, so every listener is optional-chained.
    child.stdout?.on("data", () => { sawOutput = true; });
    let sawStdout = false;
    let stderr = "";
    let stderrTail = "";
    child.stdout?.on("data", () => { sawStdout = true; });
    child.stderr?.on("data", (d) => { sawOutput = true; if (stderr.length < 4096) stderr += d; stderrTail = (stderrTail + d).slice(-4096); });
    child.on("error", (err) => done({ code: null, signal: null, spawnError: err?.message ?? String(err), sawOutput }));
    child.on("close", (code, signal) => {
      if (code === 125 && !sawStdout && /^docker: /m.test(stderr)) {
        done({ code, signal: null, spawnError: null, sawOutput: false, dockerError: stderr.replace(/\n\s*Run 'docker run --help'[^]*$/, "").trim().slice(0, 1000) });
        return;
      }
      done({ code: code ?? null, signal: signal ?? null, spawnError: null, sawOutput, stderrTail });
    });
  });
}
