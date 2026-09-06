// node-daemon/interceptors/wrapper.mjs — Wrapper interceptor (arch §14)
//
// Strategy: spawn the engine as a child process (no env-var hook exists
// for closed CLIs). Parse its stdout as JSONL TurnEvent lines. Other lines
// are passed through as raw stdout events.
//
// Only interceptor shipped in F1. Proxy (OPENAI_BASE_URL) and Hook
// (UserPromptSubmit / Stop) come in F7.

import { randomBytes } from 'node:crypto';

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
