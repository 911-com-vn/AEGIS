// node-daemon/hook_events.mjs - consume the hook-originated event feed that the
// container hook writes (AEGIS_HOOK_EVENTS) and turn each line into envelope
// emissions. Closes the gap (arch 11.5.2) where hook events died INSIDE the
// container and never reached the NATS/SSE envelope.
//
// The hook writes raw {name, payload} JSONL to a file under the sessions volume;
// this module is the HOST side that tails that same file (two views of one
// volume) and re-derives envelope events from the payload - the transformation
// runs here, in one place, not duplicated in the container.

import fs from 'node:fs';
import { handleStop } from './interceptors/hook.mjs';

//
// Map one raw JSONL line {name, payload} to envelope emissions.
// ctx: { emitTurn, engine, runId, taskId, workspaceId }
// Returns true when the line was recognized and handled.
//
export function handleHookEventLine(line, ctx) {
  let rec;
  try { rec = JSON.parse(line); } catch { return false; }
  if (!rec || typeof rec.name !== 'string') return false;
  if (rec.name === 'Stop') {
    handleStop(rec.payload || {}, {
      engine: ctx.engine,
      runId: ctx.runId, taskId: ctx.taskId, workspaceId: ctx.workspaceId,
      onEvent: (e) => { if (e.kind === 'turn_event') ctx.emitTurn(e.event); },
    });
    return true;
  }
  // UserPromptSubmit is recorded (context injection) but adds nothing to the
  // envelope here; it is already observable via the prompt. Unknown hook names
  // are acknowledged and skipped so one new hook cannot wedge the run.
  return false;
}

//
// Tail a JSONL file, calling onLine per complete line. Handles torn writes: a
// partial trailing line stays in a buffer and is only emitted once a newline
// completes it, so a concurrent append cannot lose half a record.
//
// F17-Δ21 #394 & #399: Rotation/truncation-safe bounded tail reader.
// If the file shrinks below our last offset (truncate/rotate), reset to 0.
const MAX_TAIL_CHUNK_BYTES = 1024 * 1024;

export function startHookEventTail(path, { onLine, pollMs = 200, maxChunkBytes = MAX_TAIL_CHUNK_BYTES } = {}) {
  let offset = 0;
  let buffer = '';
  let stopped = false;
  const sweep = () => {
    if (stopped) return;
    let size;
    try { size = fs.statSync(path).size; } catch { return; }
    if (size < offset) {
      offset = 0;
      buffer = '';
    }
    if (size === offset) return;
    let fd = null;
    try {
      const readLen = Math.min(size - offset, maxChunkBytes);
      fd = fs.openSync(path, 'r');
      const b = Buffer.allocUnsafe(readLen);
      fs.readSync(fd, b, 0, b.length, offset);
      offset += b.length;
      buffer += b.toString('utf8');
      let idx;
      while ((idx = buffer.indexOf('\n')) >= 0) {
        const line = buffer.slice(0, idx); buffer = buffer.slice(idx + 1);
        if (line.trim()) { try { onLine(line); } catch { /* skip a bad line */ } }
      }
    } catch { /* file churn */ } finally { if (fd !== null) { try { fs.closeSync(fd); } catch {} } }
  };
  const timer = setInterval(sweep, pollMs);
  if (typeof timer.unref === 'function') timer.unref();
  sweep();
  return { stop() { stopped = true; clearInterval(timer); }, getOffset: () => offset };
}
