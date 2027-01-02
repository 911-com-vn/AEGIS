// node-daemon/priority_outbox.mjs — [911-691][M2.5]
// Dedicated P0 priority lane for terminal run events (never starved/dropped
// when regular log buffers saturate) + ByteTailBuffer for single-decode
// UTF-8-safe tail capture in verify_commands (Orca ORC-17 / PaperClip PC-08).

const TERMINAL_SUBJECT_RE = /\.(completed|failed|cancelled|done)$/;

export function isTerminalEvent(ev) {
  if (!ev) return false;
  if (ev.priority === 'P0' || ev.terminal === true) return true;
  if (typeof ev.subject === 'string' && TERMINAL_SUBJECT_RE.test(ev.subject)) return true;
  if (typeof ev.type === 'string' && (ev.type === 'run.done' || ev.type === 'run.failed' || ev.type === 'run.cancelled' || ev.type === 'run.completed')) {
    return true;
  }
  return false;
}

/**
 * Dual-lane in-memory outbox:
 *  - `p0` lane: terminal lifecycle events — never evicted under backpressure.
 *  - `logs` lane: regular stdout/stderr events — ring-evicts oldest on overflow.
 */
export function createPriorityOutbox({ maxLogItems = 500 } = {}) {
  const cap = Math.max(1, Number(maxLogItems) || 500);
  const p0 = [];
  const logs = [];
  let droppedLogs = 0;

  return {
    enqueue(ev) {
      if (isTerminalEvent(ev)) {
        p0.push(ev);
        return { lane: 'P0', dropped: false };
      }
      if (logs.length >= cap) {
        logs.shift();
        droppedLogs += 1;
      }
      logs.push(ev);
      return { lane: 'log', dropped: false };
    },
    /** Drain P0 terminal events first, followed by regular log events. */
    drain() {
      const out = [...p0, ...logs];
      p0.length = 0;
      logs.length = 0;
      return out;
    },
    stats() {
      return { p0Count: p0.length, logCount: logs.length, droppedLogs };
    },
  };
}

/**
 * Byte-bounded tail ring buffer that accumulates raw Buffers and decodes UTF-8
 * exactly once on toString(), trimming any orphaned leading continuation bytes
 * (0x80..0xBF) created when truncation splits a multi-byte character.
 */
export class ByteTailBuffer {
  constructor(maxBytes = 64 * 1024) {
    this.maxBytes = Math.max(16, Number(maxBytes) || 64 * 1024);
    this.chunks = [];
    this.totalBytes = 0;
    this.truncated = false;
  }

  push(chunk) {
    const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk), 'utf8');
    if (buf.length === 0) return;
    if (buf.length >= this.maxBytes) {
      this.chunks = [buf.subarray(buf.length - this.maxBytes)];
      this.totalBytes = this.maxBytes;
      this.truncated = true;
      return;
    }
    this.chunks.push(buf);
    this.totalBytes += buf.length;
    while (this.totalBytes > this.maxBytes && this.chunks.length > 0) {
      const excess = this.totalBytes - this.maxBytes;
      const head = this.chunks[0];
      if (head.length <= excess) {
        this.chunks.shift();
        this.totalBytes -= head.length;
      } else {
        this.chunks[0] = head.subarray(excess);
        this.totalBytes -= excess;
      }
      this.truncated = true;
    }
  }

  toString() {
    if (this.chunks.length === 0) return '';
    let combined = Buffer.concat(this.chunks, this.totalBytes);
    // Drop orphaned UTF-8 continuation bytes (10xxxxxx) at the start after truncation.
    let start = 0;
    while (start < combined.length && (combined[start] & 0xc0) === 0x80) {
      start += 1;
    }
    if (start > 0) combined = combined.subarray(start);
    return combined.toString('utf8');
  }
}
