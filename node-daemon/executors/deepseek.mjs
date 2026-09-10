// node-daemon/executors/deepseek.mjs — DeepSeek V4.1 Flash via the
// OpenAI-compatible chat-completions API (arch §15.3). Streams the
// response and emits envelope events. Session continuity is handled by
// persisting the conversation history to the agent_sessions volume.

import { readFileSync, writeFileSync, existsSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';

const DEFAULT_BASE = 'https://api.deepseek.com';
const DEFAULT_MODEL = 'deepseek-flash'; // V4.1 Flash

// Load prior conversation history for a session (arch §15.3 resume).
function loadHistory(sessionId, sessionsDir) {
  if (!sessionId) return [];
  const p = join(sessionsDir, sessionId + '.json');
  try {
    if (existsSync(p)) return JSON.parse(readFileSync(p, 'utf8'));
  } catch { /* ignore corrupt history */ }
  return [];
}

function saveHistory(sessionId, sessionsDir, messages) {
  if (!sessionId) return;
  try {
    mkdirSync(sessionsDir, { recursive: true });
    writeFileSync(join(sessionsDir, sessionId + '.json'), JSON.stringify(messages));
  } catch (e) { /* non-fatal */ }
}

/**
 * Run a DeepSeek chat-completions call and feed output to onEvent:
 *   {kind:'stdout', line}  per content line
 *   {kind:'eof', code}     on completion
 *   {kind:'error', error}  on failure
 */
export async function runDeepSeek(prompt, onEvent, opts = {}) {
  const apiKey = process.env.DEEPSEEK_API_KEY;
  if (!apiKey) {
    onEvent({ kind: 'error', error: 'DEEPSEEK_API_KEY not set' });
    return;
  }
  const base = process.env.DEEPSEEK_BASE_URL || DEFAULT_BASE;
  const model = process.env.DEEPSEEK_MODEL || DEFAULT_MODEL;
  const sessionsDir = opts.sessionsDir || process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions';
  const sessionId = opts.sessionId || '';

  const history = loadHistory(sessionId, sessionsDir);
  const messages = [...history, { role: 'user', content: prompt }];

  let res;
  try {
    res = await fetch(base + '/chat/completions', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Authorization': 'Bearer ' + apiKey,
      },
      body: JSON.stringify({ model, messages, stream: true }),
    });
  } catch (e) {
    onEvent({ kind: 'error', error: 'deepseek fetch: ' + e.message });
    return;
  }
  if (!res.ok) {
    const body = await res.text().catch(() => '');
    onEvent({ kind: 'error', error: 'deepseek HTTP ' + res.status + ': ' + body.slice(0, 200) });
    return;
  }

  // Read the SSE stream.
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  let full = '';
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buf += decoder.decode(value, { stream: true });
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim(); buf = buf.slice(nl + 1);
        if (!line.startsWith('data:')) continue;
        const data = line.slice(5).trim();
        if (data === '[DONE]') continue;
        try {
          const chunk = JSON.parse(data);
          const delta = chunk?.choices?.[0]?.delta?.content;
          if (delta) {
            full += delta;
            onEvent({ kind: 'stdout', line: delta });
          }
        } catch { /* skip malformed chunk */ }
      }
    }
  } catch (e) {
    onEvent({ kind: 'error', error: 'deepseek stream: ' + e.message });
    return;
  }

  // Persist history for session continuity (arch §15.3).
  if (full) {
    messages.push({ role: 'assistant', content: full });
    saveHistory(sessionId, sessionsDir, messages);
  }
  onEvent({ kind: 'eof', code: 0 });
}
