import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

const TAG = (d) => `<aegis-context>${d}</aegis-context>`;

export function handleUserPromptSubmit(payload, { dossier }) {
  try {
    const p = payload && typeof payload === 'object' ? payload : {};
    let messages;
    if (typeof p.prompt === 'string') {
      messages = [{ role: 'user', content: p.prompt }];
    } else if (Array.isArray(p.messages)) {
      messages = p.messages;
    } else {
      return { stdoutJson: { continue: true }, messages: [], injected: false };
    }
    const { messages: next, injected } = appendContext(messages, dossier ?? '');
    const last = [...next].reverse().find((m) => m.role === 'user');
    const updatedPrompt = typeof last?.content === 'string' ? last.content : undefined;
    return {
      injected,
      messages: next,
      stdoutJson: {
        continue: true,
        ...(updatedPrompt ? { updatedPrompt } : {}),
        hookSpecificOutput: {
          hookEventName: 'UserPromptSubmit',
          additionalContext: injected ? TAG(dossier ?? '') : '',
        },
      },
    };
  } catch {
    return { stdoutJson: { continue: true }, messages: [], injected: false };
  }
}

export function handleStop(payload, opts = {}) {
  const onEvent = opts.onEvent ?? (() => {});
  const ev = newTurnEvent({
    runId: opts.runId ?? 'run_test',
    taskId: opts.taskId ?? 'tsk_test',
    workspaceId: opts.workspaceId ?? 'ws_test',
    engine: opts.engine ?? 'claude',
    direction: 'response',
  });
  ev.can_inject = true;
  ev.can_block = false;
  ev.messages = [];
  try {
    if (payload && typeof payload === 'object' && Array.isArray(payload.messages)) {
      ev.messages = payload.messages;
    }
  } catch {
    ev.messages = [];
  }
  onEvent({ kind: 'turn_event', event: ev });
}

export function writeHooksFile(dir, { dossier, logPath } = {}) {
  fs.mkdirSync(dir, { recursive: true });
  const cli = fileURLToPath(new URL('./hook_cli.mjs', import.meta.url));
  const settingsPath = path.join(dir, 'aegis-hooks-settings.json');
  const settings = {
    hooks: {
      UserPromptSubmit: [{
        hooks: [{ type: 'command', command: `node ${cli} user-prompt-submit` }],
      }],
      Stop: [{
        hooks: [{ type: 'command', command: `node ${cli} stop` }],
      }],
    },
  };
  fs.writeFileSync(settingsPath, JSON.stringify(settings, null, 2));
  return settingsPath;
}
