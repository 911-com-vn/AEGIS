// Resumable SHA-256 dual-window incremental JSONL scanner and O(1) linked-FIFO
// tool_call/tool_result pairing. Node ESM, no dependencies.
//
// The checkpoint holds two hashes of the consumed region: up to 4KiB at byte 0
// and up to 4KiB ending at its offset. When both still match and the file is not
// shorter, only the appended bytes are read; otherwise (truncation, rotation,
// rewrite) the scan rewinds to byte 0. A partial trailing line is held back.
import { createHash } from 'node:crypto';
import { open } from 'node:fs/promises';

export const WINDOW_BYTES = 4096;
const READ_CHUNK_BYTES = 64 * 1024;
const NEWLINE = 0x0a;
const sha256 = (buf) => createHash('sha256').update(buf).digest('hex');

async function readRange(fh, start, end) {
  const length = end - start;
  if (length <= 0) return Buffer.alloc(0);
  const buf = Buffer.allocUnsafe(length);
  let got = 0;
  while (got < length) {
    const { bytesRead } = await fh.read(buf, got, length - got, start + got);
    if (bytesRead === 0) break;
    got += bytesRead;
  }
  return buf.subarray(0, got);
}

async function windowHashes(fh, offset) {
  const prefix = await readRange(fh, 0, Math.min(WINDOW_BYTES, offset));
  const tail = await readRange(fh, Math.max(0, offset - WINDOW_BYTES), offset);
  return { prefix, tail, prefixWindowHash: sha256(prefix), tailWindowHash: sha256(tail) };
}

// Parses lines in [start, end); `chunk` is the scanned range when it fit in one read.
async function scanRange(fh, start, end) {
  const records = [];
  let malformed = 0;
  let offset = start;
  let carry = null;
  let chunks = 0;
  let chunk = null;
  for (let pos = start; pos < end; ) {
    chunk = await readRange(fh, pos, Math.min(pos + READ_CHUNK_BYTES, end));
    if (chunk.length === 0) break;
    pos += chunk.length;
    chunks += 1;
    const buf = carry ? Buffer.concat([carry, chunk]) : chunk;
    let lineStart = 0;
    for (let nl = buf.indexOf(NEWLINE, lineStart); nl !== -1; nl = buf.indexOf(NEWLINE, lineStart)) {
      const text = buf.toString('utf8', lineStart, nl).trim();
      lineStart = nl + 1;
      offset = pos - (buf.length - lineStart);
      if (text === '') continue;
      try { records.push(JSON.parse(text)); } catch { malformed += 1; }
    }
    carry = lineStart < buf.length ? buf.subarray(lineStart) : null;
  }
  return { records, malformed, offset, chunk: chunks === 1 ? chunk : null };
}

// Returns { records, bytesRead, windowBytesRead, rewound, malformed, partialBytes, checkpoint }:
// bytesRead is the scanned payload (offset..EOF, or 0..EOF after a rewind) and
// windowBytesRead the bytes read to hash the two 4KiB windows.
export async function scanJsonlIncremental(filePath, checkpoint = null) {
  const fh = await open(filePath, 'r');
  try {
    const { size } = await fh.stat();
    const offset = checkpoint?.offset;
    const resumable = Number.isInteger(offset) && offset > 0;
    let resume = null; // the verified windows, when the checkpoint still matches
    if (resumable) {
      const windows = size >= offset ? await windowHashes(fh, offset) : null;
      if (windows && windows.prefixWindowHash === checkpoint.prefixWindowHash
        && windows.tailWindowHash === checkpoint.tailWindowHash) resume = windows;
    }
    const start = resume ? offset : 0;
    const rewound = resumable && !resume;
    const scan = await scanRange(fh, start, size);
    const consumed = scan.offset;
    let windowBytesRead = resume ? resume.prefix.length + resume.tail.length : 0;
    let next;
    if (resume && scan.chunk) {
      // Derive the next windows from the bytes already in hand: no extra I/O.
      const appended = consumed - start;
      const prefix = start >= WINDOW_BYTES ? resume.prefix
        : Buffer.concat([resume.prefix, scan.chunk.subarray(0, Math.min(WINDOW_BYTES, consumed) - start)]);
      const tail = appended >= WINDOW_BYTES ? scan.chunk.subarray(appended - WINDOW_BYTES, appended)
        : Buffer.concat([
          resume.tail.subarray(Math.max(0, resume.tail.length - (WINDOW_BYTES - appended))),
          scan.chunk.subarray(0, appended),
        ]);
      next = { prefixWindowHash: sha256(prefix), tailWindowHash: sha256(tail) };
    } else {
      next = await windowHashes(fh, consumed);
      windowBytesRead += next.prefix.length + next.tail.length;
    }
    return {
      records: scan.records, bytesRead: size - start, windowBytesRead, rewound,
      malformed: scan.malformed, partialBytes: size - consumed,
      checkpoint: { offset: consumed, prefixWindowHash: next.prefixWindowHash, tailWindowHash: next.tailWindowHash },
    };
  } finally {
    await fh.close();
  }
}

// Pairs tool_call with tool_result events in one linear pass: a result carrying a
// tool_call_id matches the pending call with that id, otherwise it takes the oldest
// unkeyed call from a linked FIFO queue.
export function pairToolEvents(events) {
  const pairs = [];
  const lateResults = [];
  const keyedCalls = new Map();
  const earlyResults = new Map();
  let head = null;
  let tail = null;
  const pushFifo = (event) => {
    const node = { event, next: null };
    if (tail) tail.next = node; else head = node;
    tail = node;
  };
  const popFifo = () => {
    const node = head;
    if (!node) return null;
    head = node.next;
    if (!head) tail = null;
    return node.event;
  };
  for (const event of events) {
    if (!event || typeof event !== 'object') continue;
    const id = typeof event.tool_call_id === 'string' && event.tool_call_id !== '' ? event.tool_call_id : null;
    if (event.type === 'tool_call') {
      const early = id !== null ? earlyResults.get(id) : undefined;
      if (early !== undefined) {
        earlyResults.delete(id);
        pairs.push({ call: event, result: early });
      } else if (id !== null && !keyedCalls.has(id)) {
        keyedCalls.set(id, event);
      } else {
        pushFifo(event);
      }
    } else if (event.type === 'tool_result') {
      const call = id !== null ? keyedCalls.get(id) : undefined;
      const fifo = call === undefined ? popFifo() : null;
      if (call !== undefined) keyedCalls.delete(id);
      if (call !== undefined || fifo !== null) pairs.push({ call: call ?? fifo, result: event });
      else if (id !== null && !earlyResults.has(id)) earlyResults.set(id, event);
      else lateResults.push(event);
    }
  }
  const unmatchedCalls = [...keyedCalls.values()];
  for (let node = head; node; node = node.next) unmatchedCalls.push(node.event);
  return { pairs, unmatchedCalls, unmatchedResults: [...earlyResults.values(), ...lateResults] };
}
