// node-daemon/prompt_journal.mjs — [911-691][M2.5]
// 2-Record Fsync Prompt Journal (received -> dispatched) ensuring a crash
// right before CLI prompt injection never causes duplicate prompt delivery
// (PaperClip PC-06..08).

import fs from 'node:fs';
import path from 'node:path';

function appendRecordFsync(journalPath, record) {
  fs.mkdirSync(path.dirname(journalPath), { recursive: true });
  const line = JSON.stringify(record) + '\n';
  const fd = fs.openSync(journalPath, 'a');
  try {
    fs.writeSync(fd, line, null, 'utf8');
    fs.fsyncSync(fd);
  } finally {
    fs.closeSync(fd);
  }
}

export function createPromptJournal(journalPath) {
  return {
    recordReceived(promptId, meta = {}) {
      if (!promptId) throw new Error('promptId required');
      appendRecordFsync(journalPath, {
        phase: 'received',
        prompt_id: String(promptId),
        ts: Date.now(),
        ...meta,
      });
    },
    recordDispatched(promptId, meta = {}) {
      if (!promptId) throw new Error('promptId required');
      appendRecordFsync(journalPath, {
        phase: 'dispatched',
        prompt_id: String(promptId),
        ts: Date.now(),
        ...meta,
      });
    },
  };
}

/**
 * Replay the 2-record journal after a restart/crash:
 *  - `dispatched`: prompt IDs already delivered to CLI (MUST NOT re-dispatch)
 *  - `pending`: prompt IDs recorded as `received` without `dispatched`
 */
export function recoverPendingDispatches(journalPath) {
  const received = new Map();
  const dispatched = new Set();
  if (!fs.existsSync(journalPath)) {
    return { pending: [], dispatched: [] };
  }
  const raw = fs.readFileSync(journalPath, 'utf8');
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    let rec;
    try {
      rec = JSON.parse(trimmed);
    } catch {
      // Ignore torn trailing line after hard power loss.
      continue;
    }
    if (!rec?.prompt_id) continue;
    if (rec.phase === 'received') {
      received.set(rec.prompt_id, rec);
    } else if (rec.phase === 'dispatched') {
      dispatched.add(rec.prompt_id);
      received.delete(rec.prompt_id);
    }
  }
  return {
    pending: Array.from(received.values()),
    dispatched: Array.from(dispatched),
  };
}
