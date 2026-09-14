import fs from 'node:fs';
import { dirname, join } from 'node:path';
import { handleUserPromptSubmit, handleStop } from './hook.mjs';

const mode = process.argv[2];
const raw = fs.readFileSync(0, 'utf8');
let payload = {};
try { payload = JSON.parse(raw); } catch { payload = { raw }; }

// AEGIS_HOOK_EVENTS is an absolute path (inside the container) to a JSONL feed
// that the daemon tails on the host side of the sessions volume. Every hook
// fires here as a raw {name, payload} line; the daemon re-derives envelope
// events from the payload (single source of the transformation, on the host).
// This is what closes the gap where hook events died inside the container and
// never reached the envelope.
const eventsPath = process.env.AEGIS_HOOK_EVENTS;
function record(name, p) {
  if (!eventsPath) return;
  try {
    fs.mkdirSync(dirname(eventsPath), { recursive: true });
    fs.appendFileSync(eventsPath, JSON.stringify({ name, occurred_at: new Date().toISOString(), payload: p }) + '\n');
  } catch { /* best effort: events must never break the agent */ }
}

// Legacy per-hook log line, kept for local debugging (AEGIS_HOOK_LOG).
const logPath = process.env.AEGIS_HOOK_LOG;
function log(obj) {
  if (!logPath) return;
  fs.appendFileSync(logPath, JSON.stringify(obj) + '\n');
}

if (mode === 'user-prompt-submit') {
  const r = handleUserPromptSubmit(payload, { dossier: process.env.AEGIS_DOSSIER || 'live-f7-probe' });
  log({ event: 'UserPromptSubmit', injected: r.injected, updatedPrompt: r.stdoutJson.updatedPrompt });
  record('UserPromptSubmit', { injected: r.injected, prompt: payload });
  // The stdoutJson below is the hook CONTRACT for UserPromptSubmit: Claude Code
  // consumes stdout to apply updatedPrompt / additionalContext. Never break it.
  process.stdout.write(JSON.stringify(r.stdoutJson));
} else if (mode === 'stop') {
  handleStop(payload, { onEvent: (e) => log({ event: 'Stop', turn: e }) });
  log({ event: 'Stop' });
  record('Stop', payload);
} else {
  process.stderr.write('usage: hook_cli.mjs user-prompt-submit|stop\n');
  process.exit(2);
}
