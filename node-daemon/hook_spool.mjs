// node-daemon/hook_spool.mjs — F17-Δ8 #59:
// Append-only spool for hook events so gateway restarts never drop telemetry.

import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';

export function appendHookSpool(filePath, event) {
  mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
  appendFileSync(filePath, JSON.stringify(event) + '\n', { encoding: 'utf8', mode: 0o600 });
}

export function drainHookSpool(filePath) {
  if (!existsSync(filePath)) return [];
  const raw = readFileSync(filePath, 'utf8');
  writeFileSync(filePath, '', { encoding: 'utf8', mode: 0o600 });
  const events = [];
  for (const line of raw.split('\n')) {
    if (!line.trim()) continue;
    try { events.push(JSON.parse(line)); } catch { /* skip corrupt tail */ }
  }
  return events;
}
