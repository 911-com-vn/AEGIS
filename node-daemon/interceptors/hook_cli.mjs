import fs from 'node:fs';
import { handleUserPromptSubmit, handleStop } from './hook.mjs';

const mode = process.argv[2];
const raw = fs.readFileSync(0, 'utf8');
let payload = {};
try { payload = JSON.parse(raw); } catch { payload = { raw }; }

const logPath = process.env.AEGIS_HOOK_LOG;
function log(obj) {
  if (!logPath) return;
  fs.appendFileSync(logPath, JSON.stringify(obj) + '\n');
}

if (mode === 'user-prompt-submit') {
  const r = handleUserPromptSubmit(payload, { dossier: process.env.AEGIS_DOSSIER || 'live-f7-probe' });
  log({ event: 'UserPromptSubmit', injected: r.injected, updatedPrompt: r.stdoutJson.updatedPrompt });
  process.stdout.write(JSON.stringify(r.stdoutJson));
} else if (mode === 'stop') {
  handleStop(payload, { onEvent: (e) => log({ event: 'Stop', turn: e }) });
  log({ event: 'Stop' });
} else {
  process.stderr.write('usage: hook_cli.mjs user-prompt-submit|stop\n');
  process.exit(2);
}
