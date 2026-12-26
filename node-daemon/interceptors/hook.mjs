import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

const TAG = (d) => `<aegis-context>${d}</aegis-context>`;

// F12 D5: scrub common PII from session summaries before they reach the
// Knowledge Plane. Mirrors internal/redact (Go). Lossy by design.
const PII_PATTERNS = [
  // arch 19.1; first, since the general patterns would cut these in half
  /\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?|nats|sqlserver):\/\/[^\s@"'<>]*:[^\s"'<>]+@[^\s"'<>]*/gi,
  /\b[a-z][a-z0-9+.-]*:\/\/[^\s:/@"'<>]*:[^\s/@"'<>]+@[^\s"'<>]*/gi,
  /\b(?:x-api-key:[ \t]*[^\s$<{*]{6,}|authorization:[ \t]*(?:basic|bearer|token|digest)[ \t]+[^\s$<{*]{6,}|(?:set-)?cookie:[ \t]*[^\s=;]+=[^\r\n]+)/gi,
  /\b[A-Z0-9_]*(?:API_?KEY|TOKEN|SECRET(?:_[A-Z0-9_]+)?|PASSWORD|PASSWD)\s*=\s*["']?[^\s"'$<{(*]{4,}["']?/g,
  /\b0\d{11}\b/g,                                       // CCCD
  /(?:\+84[ .-]?|\b0)[35789](?:[ .-]?\d){8}\b/g,         // VN mobile
  /(?:CMND|CCCD|căn cước(?: công dân)?|chứng minh nhân dân|số tài khoản|STK)(?:\s+số)?\s*(?:là|[:=#])?\s*\d[\d .-]{4,}\d/gi,
  /(?:lương|thu nhập|thực lĩnh|thực nhận)[^\r\n]{0,40}?(?:\d[\d.,]{4,}|\d[\d.,]*\s*(?:triệu|tr|nghìn|k|vnđ|vnd|đồng|đ|₫))/gi,
  /\b[^@\s]+@[^@\s]+\.[^@\s]+\b/gi,                 // email
  /\b(?:\d{1,3}\.){3}\d{1,3}\b/g,                    // IPv4
  /\b\d{3}-\d{2}-\d{4}\b/g,                          // SSN
  /\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b/g, // JWT
  /\bBearer\s+[A-Za-z0-9._-]{20,}/gi,                  // Bearer token
  /\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b/gi,          // API keys
];
export function redactText(text) {
  if (typeof text !== 'string') return text;
  let out = text;
  for (const re of PII_PATTERNS) out = out.replace(re, '***');
  return out;
}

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

function extractAssistantTextFromTranscript(transcriptPath) {
  if (typeof transcriptPath !== 'string' || !transcriptPath) return '';
  try {
    const raw = fs.readFileSync(transcriptPath, 'utf8');
    const lines = raw.split('\n').filter((l) => l.trim());
    for (let i = lines.length - 1; i >= 0; i--) {
      try {
        const entry = JSON.parse(lines[i]);
        const msg = entry?.message ?? entry;
        if (msg?.role !== 'assistant' && entry?.type !== 'assistant') continue;
        if (typeof msg?.content === 'string' && msg.content.trim()) return msg.content;
        if (Array.isArray(msg?.content)) {
          const text = msg.content
            .filter((b) => b?.type === 'text' && typeof b?.text === 'string')
            .map((b) => b.text)
            .join('\n')
            .trim();
          if (text) return text;
        }
      } catch { /* skip malformed line */ }
    }
  } catch { /* transcript not reachable on host */ }
  return '';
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
    if (payload && typeof payload === 'object') {
      if (Array.isArray(payload.messages) && payload.messages.length > 0) {
        // F12 D5: redact PII from message content before the summary is
        // persisted to the Knowledge Plane.
        ev.messages = payload.messages.map((m) => ({
          ...m,
          content: typeof m?.content === 'string' ? redactText(m.content) : m?.content,
        }));
      } else {
        // Claude Code's native Stop hook sends `last_assistant_message`
        // (and/or `transcript_path`) rather than a `messages` array.
        const candidate =
          (typeof payload.last_assistant_message === 'string' && payload.last_assistant_message) ||
          (typeof payload.last_assistant_message?.content === 'string' && payload.last_assistant_message.content) ||
          (typeof payload.result === 'string' && payload.result) ||
          (typeof payload.text === 'string' && payload.text) ||
          (typeof payload.output === 'string' && payload.output) ||
          extractAssistantTextFromTranscript(payload.transcript_path);
        if (candidate && candidate.trim()) {
          ev.messages = [{ role: 'assistant', content: redactText(candidate) }];
        }
      }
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
