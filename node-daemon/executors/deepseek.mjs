// node-daemon/executors/deepseek.mjs — DeepSeek V4.1 Flash via the
// OpenAI-compatible chat-completions API (arch §15.3). Streams the
// response and emits envelope events. Session continuity is handled by
// persisting the conversation history to the agent_sessions volume.

import { readFileSync, writeFileSync, existsSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';

const DEFAULT_BASE = 'https://api.deepseek.com';

import { resolveModel, makeModelCache } from './deepseek_discovery.mjs';
import { deepseekCostUSD, estimateUsage } from './deepseek_pricing.mjs';
// Discovered model catalog, cached by a fingerprint of (base, key) for the
// daemon's lifetime. See deepseek_discovery.mjs - the model id comes from the
// provider, not from a hard-coded marketing name (deepseek-v4.1-flash !=
// deepseek-flash caused HTTP 400).
const deepseekModelCache = makeModelCache();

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
  // Discover the VALID model id from the provider instead of trusting a
  // hard-coded name; DEEPSEEK_MODEL, if set, is validated against the catalog
  // (a marketing name warns before the run, not with HTTP 400 mid-run).
  // F17 §8.1/R12: a per-run model (from DispatchTask.model) overrides the
  // node-wide DEEPSEEK_MODEL, still validated against the discovered catalog.
  // Passed as an option, never by mutating process.env (concurrent runs).
  const modelCtx = await resolveModel({
    base,
    apiKey,
    envModel: opts.model || process.env.DEEPSEEK_MODEL,
    cache: deepseekModelCache,
  });
  const model = modelCtx.model;
  if (modelCtx.warning) console.warn('deepseek: ' + modelCtx.warning);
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
      body: JSON.stringify({ model, messages, stream: true, stream_options: { include_usage: true } }),
      signal: opts.signal,
    });
  } catch (e) {
    onEvent({ kind: 'error', error: 'deepseek fetch: ' + e.message });
    return;
  }
  if (!res.ok) {
    const body = await res.text().catch(() => '');
    const after = res.headers?.get?.('retry-after');
    onEvent({ kind: 'error', error: 'deepseek HTTP ' + res.status + ': ' + body.slice(0, 200) + (after ? ' (retry-after: ' + after.slice(0, 40) + ')' : '') });
    return;
  }

  // Read the SSE stream.
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  let full = '';
  let usage = null;
  let thought = '';
  // One cost per run: the gateway charges the task budget and the spend limit
  // from it. Without usage from the API it is estimated from the text.
  const reportCost = () => {
    const estimated = !usage;
    const counted = usage ?? estimateUsage(messages.map((m) => m.content).join(''), thought + full);
    const cost_usd = deepseekCostUSD(model, counted);
    if (cost_usd > 0) {
      onEvent({ kind: 'stdout', event: { type: 'run.note', detail: estimated ? 'cost estimated from text length' : 'model cost', cost_usd } });
    }
  };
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
          if (chunk?.usage) usage = chunk.usage;
          thought += chunk?.choices?.[0]?.delta?.reasoning_content ?? '';
          const delta = chunk?.choices?.[0]?.delta?.content;
          if (delta) {
            full += delta;
            // A token is a fragment, not a line: stream it as a delta.
            onEvent({ kind: 'stdout', event: { type: 'run.output.delta', text: delta } });
          }
        } catch { /* skip malformed chunk */ }
      }
    }
  } catch (e) {
    // The tokens up to here are billed all the same. With no text yet, stay
    // silent: a note would count as output and stop the daemon retrying.
    if (full) reportCost();
    onEvent({ kind: 'error', error: 'deepseek stream: ' + e.message });
    return;
  }

  // Persist history for session continuity (arch §15.3).
  if (full) {
    messages.push({ role: 'assistant', content: full });
    saveHistory(sessionId, sessionsDir, messages);
  }
  reportCost();
  onEvent({ kind: 'eof', code: 0 });
}
