// node-daemon/executors/deepseek.mjs — DeepSeek V4.1 Flash via the
// OpenAI-compatible chat-completions API (arch §15.3). Streams the
// response and emits envelope events. Session continuity is handled by
// persisting the conversation history to the agent_sessions volume.

import { readFileSync, writeFileSync, existsSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';

const DEFAULT_BASE = 'https://api.deepseek.com';

import { resolveModel, makeModelCache } from './deepseek_discovery.mjs';
import { deepseekCostUSD, estimateUsage } from './deepseek_pricing.mjs';
import { buildView, compact, estimateTokens, isContextOverflow } from '../compaction.mjs';
import { resolveCompactWindow } from '../compaction_prefs.mjs';
import { withReplay } from '../session_replay.mjs';
// Discovered model catalog, cached by a fingerprint of (base, key) for the
// daemon's lifetime. See deepseek_discovery.mjs - the model id comes from the
// provider, not from a hard-coded marketing name (deepseek-v4.1-flash !=
// deepseek-flash caused HTTP 400).
const deepseekModelCache = makeModelCache();

// Load prior conversation history for a session (arch §15.3 resume). The fold
// record is a file of its own: the history itself is never rewritten.
// It becomes the name of a file.
const SESSION = /^[A-Za-z0-9_-]{1,128}$/;

function loadSession(sessionId, sessionsDir, suffix, fallback) {
  if (!sessionId) return fallback;
  const p = join(sessionsDir, sessionId + suffix);
  try {
    if (existsSync(p)) return JSON.parse(readFileSync(p, 'utf8')) ?? fallback;
  } catch { /* ignore corrupt history */ }
  return fallback;
}

function saveSession(sessionId, sessionsDir, suffix, value) {
  if (!sessionId) return;
  try {
    mkdirSync(sessionsDir, { recursive: true });
    writeFileSync(join(sessionsDir, sessionId + suffix), JSON.stringify(value));
  } catch (e) { /* non-fatal */ }
}

/**
 * Run a DeepSeek chat-completions call and feed output to onEvent:
 *   {kind:'stdout', line}  per content line
 *   {kind:'eof', code}     on completion
 *   {kind:'error', error}  on failure
 *
 * opts.replay is the recorded history of the session. It goes before the prompt
 * when this node has no history of its own, or an old one (opts.sessionStale).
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
  if (sessionId && !SESSION.test(sessionId)) throw new Error('invalid session id');

  const history = loadSession(sessionId, sessionsDir, '.json', []);
  const lost = Boolean(opts.replay) && (history.length === 0 || opts.sessionStale === true);
  if (lost) {
    // Told outside onEvent, as below: output would stop the daemon from retrying.
    opts.onReplay?.(history.length === 0 ? 'the session is not on this node' : 'the session went on on another node');
  }
  const messages = [...history, { role: 'user', content: lost ? withReplay(opts.replay, prompt) : prompt }];
  const window = resolveCompactWindow('deepseek', opts.compactionWindows);
  let fold = loadSession(sessionId, sessionsDir, '.fold.json', null);
  // What the run has cost so far, over the attempts of the daemon. The gateway
  // keeps the highest figure of a run, so each report is a total.
  const spent = opts.spent ?? { usd: 0 };

  const post = (body) => fetch(base + '/chat/completions', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Authorization': 'Bearer ' + apiKey,
    },
    body: JSON.stringify({ model, ...body }),
    signal: opts.signal,
  });
  // Returns false when nothing was folded; the conversation is then as it was.
  const foldTo = async (room, why) => {
    const before = estimateTokens(buildView(messages, fold));
    try {
      const next = await compact(messages, fold, {
        keepTokens: Math.floor(room * 0.3),
        inputTokens: Math.floor(room * 0.5),
        summarize: async (request, maxTokens) => {
          const r = await post({ messages: request, max_tokens: maxTokens });
          if (!r.ok) throw new Error('HTTP ' + r.status);
          const answer = await r.json();
          const text = answer?.choices?.[0]?.message?.content ?? '';
          spent.usd += deepseekCostUSD(model, answer?.usage ?? estimateUsage(request.map((m) => m.content).join(''), text));
          opts.onSpent?.(spent.usd);
          return text;
        },
      });
      if (!next) return false;
      fold = next;
    } catch (e) {
      if (!opts.signal?.aborted) console.warn('deepseek: the conversation could not be shortened: ' + e.message);
      return false;
    }
    saveSession(sessionId, sessionsDir, '.fold.json', fold);
    opts.onCompact?.({ why, before_tokens: before, after_tokens: estimateTokens(buildView(messages, fold)) });
    return true;
  };

  let view = buildView(messages, fold);
  if (estimateTokens(view) > window) {
    await foldTo(window, 'limit');
    view = buildView(messages, fold);
  }
  let res;
  for (let retried = false; ; retried = true) {
    try {
      res = await post({ messages: view, stream: true, stream_options: { include_usage: true } });
    } catch (e) {
      onEvent({ kind: 'error', error: 'deepseek fetch: ' + e.message });
      return;
    }
    if (res.ok) break;
    const body = await res.text().catch(() => '');
    // Its limit is smaller than we thought: aim well below what was refused.
    if (!retried && isContextOverflow(res.status, body)
      && await foldTo(Math.min(window, estimateTokens(view)) / 2, 'overflow')) {
      view = buildView(messages, fold);
      continue;
    }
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
    const counted = usage ?? estimateUsage(view.map((m) => m.content).join(''), thought + full);
    const cost_usd = Number((deepseekCostUSD(model, counted) + spent.usd).toFixed(6));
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
    saveSession(sessionId, sessionsDir, '.json', messages);
  }
  reportCost();
  onEvent({ kind: 'eof', code: 0 });
}
