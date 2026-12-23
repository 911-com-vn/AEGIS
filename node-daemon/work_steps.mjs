// node-daemon/work_steps.mjs — F17-Δ5 #5: Scoped Work-Steps Capture (v2).
//
// Keys work-step logs by sha256(aegis_session_id) rather than a provider's
// native session/turn ID so two engines or nodes sharing AEGIS_AGENT_SESSIONS
// never overwrite or bleed tool outputs into each other.

import { createHash } from 'node:crypto';
import { appendFileSync, existsSync, mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

export const WORK_STEPS_SCHEMA = 'provider-work-steps/v2';

export function scopedSessionKey(aegisSessionId) {
  const id = String(aegisSessionId ?? '').trim();
  if (!id) throw new Error('work_steps: aegisSessionId is required');
  return createHash('sha256').update(id).digest('hex');
}

export function workStepsPath(baseDir, aegisSessionId) {
  if (!baseDir) throw new Error('work_steps: baseDir is required');
  return join(baseDir, 'provider-work-steps', 'v2', scopedSessionKey(aegisSessionId), 'steps.ndjson');
}

export function appendWorkStep({ baseDir, aegisSessionId, engine, turnId, kind, summary, detail, now = new Date().toISOString() }) {
  const filePath = workStepsPath(baseDir, aegisSessionId);
  const dir = join(baseDir, 'provider-work-steps', 'v2', scopedSessionKey(aegisSessionId));
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const entry = {
    schema: WORK_STEPS_SCHEMA,
    ts: now,
    engine: engine || 'unknown',
    turn_id: turnId || null,
    kind: kind || 'note',
    summary: String(summary ?? '').slice(0, 500),
    detail: detail === undefined ? undefined : String(detail).slice(0, 4000),
  };
  appendFileSync(filePath, JSON.stringify(entry) + '\n', { encoding: 'utf8', mode: 0o600 });
  return { filePath, entry };
}

export function readWorkSteps(baseDir, aegisSessionId, limit = 100) {
  const filePath = workStepsPath(baseDir, aegisSessionId);
  if (!existsSync(filePath)) return [];
  const lines = readFileSync(filePath, 'utf8')
    .split('\n')
    .filter(Boolean);
  const slice = limit > 0 ? lines.slice(-limit) : lines;
  return slice.map((l) => JSON.parse(l));
}
