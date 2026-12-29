// node-daemon/diagnostics.mjs — Structured provider / MCP / telemetry error
// classification (F17-Δ4 #3, adapted from openbot-hub/openbot
// `src/backend/agent/provider-diagnostics.ts`).
//
// Gives operators and F20 metrics actionable failure categories instead of
// conflating billing/quota limits or noisy OTel export errors with agent bugs.

import { translateNetworkError } from './concurrency_wave_i.mjs';
import { formatErrorChain } from './arch_p1_wave_m.mjs';

export { translateNetworkError, formatErrorChain };

/**
 * True when a log line originates from OpenTelemetry / telemetry export
 * infrastructure rather than the agent or its provider.
 */
export function isTelemetryExportDiagnostic(message) {
  const text = String(message ?? '');
  if (!text) return false;
  if (/aegis/i.test(text)) return false;
  return /\b(?:batch(?:span|log|logrecord)processor|(?:span|log|logrecord|metric)exporter|opentelemetry|otlp|otel)\b/i.test(text);
}

/**
 * True when a diagnostic line comes from an MCP server/subprocess.
 */
export function isMcpSubsystemDiagnostic(message) {
  const text = String(message ?? '');
  return /\b(mcp|rmcp)\b|\bworker quit with (?:fatal|join error|reason):/i.test(text);
}

/**
 * Classify a failure/error string (or Error with cause chain) into a structured
 * diagnostic object.
 *
 * @param {string|Error} message
 * @returns {{category: string, retryable: boolean, summary: string, networkHint?: string}}
 */
export function classifyProviderError(message) {
  const errObj = message && typeof message === 'object' ? message : null;
  const text = errObj ? formatErrorChain(errObj).trim() : String(message ?? '').trim();
  if (!text) return { category: 'unknown', retryable: false, summary: 'empty error' };

  let chainCode = '';
  for (let cur = errObj, depth = 0; cur && depth < 4; cur = cur.cause, depth += 1) {
    if (typeof cur.code === 'string' && cur.code.trim()) {
      chainCode = cur.code.trim().toUpperCase();
      break;
    }
  }
  const codeMatch = /\b(ECONNRESET|ETIMEDOUT|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|CERT_[A-Z_]+)\b/i.exec(text);
  const netCode = chainCode || (codeMatch ? codeMatch[1].toUpperCase() : '');
  const withNetHint = (diag) => (netCode ? { ...diag, networkHint: translateNetworkError(netCode) } : diag);

  if (isTelemetryExportDiagnostic(text)) {
    return { category: 'telemetry_noise', retryable: false, summary: 'telemetry export error (non-fatal to agent)' };
  }

  // Disk guard from provider_temp.mjs
  if (/temp_disk_space|insufficient disk space/i.test(text)) {
    return { category: 'disk_space', retryable: false, summary: 'node temp directory free disk space below minimum' };
  }

  // MCP-specific taxonomy (checked before generic HTTP/auth checks)
  if (isMcpSubsystemDiagnostic(text)) {
    if (/\bAuth ?Required\b|\bunauthori[sz]ed\b|\bnot (?:authenticated|logged in)\b|\b(?:HTTP|status(?:\s+code)?)\W{0,3}401\b/i.test(text)) {
      return { category: 'mcp_auth', retryable: false, summary: 'MCP server requires authentication' };
    }
    if (/\btimed out\b|\bdeadline has elapsed\b/i.test(text)) {
      return { category: 'mcp_timeout', retryable: true, summary: 'MCP server request timed out' };
    }
    if (/\b(?:HTTP|status(?:\s+code)?)\W{0,3}5\d\d\b|\bservice unavailable\b|\bbad gateway\b|\bgateway time-?out\b/i.test(text)) {
      return { category: 'mcp_unavailable', retryable: true, summary: 'MCP server returned 5xx / unavailable' };
    }
    if (/\bECONNREFUSED\b|\bECONNRESET\b|\bENOTFOUND\b|\bEAI_AGAIN\b|\bdns error\b|\bconnection (?:refused|reset)\b|\bno route to host\b/i.test(text)) {
      return { category: 'mcp_unreachable', retryable: true, summary: 'MCP server unreachable' };
    }
    return { category: 'mcp_failed', retryable: false, summary: 'MCP subsystem error' };
  }

  // Quota / billing exhausted (OpenAI Codex, OpenCode Free, Anthropic credits, Google timed quota)
  if (/quota exceeded|exceeded your current quota|quota will reset|usage limit reached|insufficient_quota|insufficient balance|credit balance is too low|\b(?:hit|reached|exceeded) your (?:[\w-]+ ){0,3}limit\b|\bout of (?:extra )?(?:usage|credits)\b|\bbilling(?:_|[ -])(?:error|details|issue|limit|hard|not active)/i.test(text)) {
    return { category: 'quota', retryable: false, summary: 'provider quota or billing limit exhausted' };
  }

  // Transient rate limit (429 / RESOURCE_EXHAUSTED)
  if (/\bRESOURCE_EXHAUSTED\b|\btoo many requests\b|\brate[ _-]?limit|\b(?:HTTP|status|code)\W{0,4}429\b/i.test(text)) {
    return { category: 'rate_limit', retryable: true, summary: 'provider rate limit (429)' };
  }

  // Auth / invalid API key / not logged in
  if (/incorrect api key|invalid api key|api_key_invalid|not logged in|authentication failed|token refresh failed|unauthori[sz]ed|\b(?:HTTP|status|code)\W{0,4}401\b/i.test(text)) {
    return { category: 'auth', retryable: false, summary: 'provider authentication failed or missing credentials' };
  }

  // Model unavailable / unknown model ID
  if (/unknown model|model.{0,40}(?:not found|not supported|does not exist|unavailable|retired)|\b(?:HTTP|status|code)\W{0,4}410\b/i.test(text)) {
    return { category: 'model_unavailable', retryable: false, summary: 'requested model unavailable or unsupported' };
  }

  // Transient network / server failures
  if (
    /\bECONNREFUSED\b|\bECONNRESET\b|\bENOTFOUND\b|\bETIMEDOUT\b|\bEAI_AGAIN\b|\btls handshake timeout\b|\bUNAVAILABLE\b|\bDEADLINE_EXCEEDED\b|\b(?:HTTP|status|code)\W{0,4}50[0-4]\b/i.test(text) ||
    /^(ECONNREFUSED|ECONNRESET|ENOTFOUND|ETIMEDOUT|EAI_AGAIN)$/.test(netCode)
  ) {
    return withNetHint({ category: 'network', retryable: true, summary: 'transient provider network or 5xx error' });
  }

  return withNetHint({ category: 'unknown', retryable: false, summary: text.slice(0, 140) });
}

/** A reset further away than this is a misreading, not a limit. */
export const MAX_RESET_AHEAD_MS = 8 * 24 * 3600_000;

const MONTHS = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec'];
const UNIT_MS = { d: 86_400_000, h: 3_600_000, m: 60_000, s: 1000 };

function zoneParts(ms, timeZone) {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric',
  }).formatToParts(ms);
  return Object.fromEntries(parts.filter((p) => p.type !== 'literal').map((p) => [p.type, Number(p.value)]));
}

/** The moment a clock in timeZone shows this. */
function fromZone(timeZone, year, month, day, hour, minute) {
  const wall = Date.UTC(year, month, day, hour, minute);
  const offset = (at) => {
    const p = zoneParts(at, timeZone);
    return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - Math.floor(at / 1000) * 1000;
  };
  // The second pass is for a daylight saving change in between.
  return wall - offset(wall - offset(wall));
}

/**
 * When a limit resets, as an ISO time, or undefined when the text does not say
 * it or says something impossible.
 *
 * @param {string} message
 * @param {{now?: number, timeZone?: string}} [opts] timeZone is that of the CLI,
 *   for a clock time that names none.
 */
export function parseResetTime(message, { now = Date.now(), timeZone } = {}) {
  const text = String(message ?? '').slice(0, 4096);
  const valid = (ms) => (Number.isFinite(ms) && ms > now && ms <= now + MAX_RESET_AHEAD_MS ? new Date(ms).toISOString() : undefined);

  const epoch = /limit reached\|(\d{10})(\d{3})?\b/i.exec(text) ?? /\bresets?_?at["']?\s*[:=]\s*"?(\d{10})(\d{3})?\b/i.exec(text);
  if (epoch) return valid(Number(epoch[1]) * 1000);

  const after = /\bretry[-_ ]after(?:[-_ ]seconds)?["']?\s*[:=]?\s*"?(\d+(?:\.\d+)?)\b(?!\s*(?:d|h|m)\w*\b)/i.exec(text);
  if (after) return valid(now + Number(after[1]) * 1000);
  const afterDate = /\bretry-after["']?\s*[:=]\s*"?(\w{3}, \d{1,2} \w{3} \d{4} [\d:]{8} GMT)/i.exec(text);
  if (afterDate) return valid(Date.parse(afterDate[1]));

  const lead = /\b(?:resets?|try again|retry|available again)\b(?:\s+(?:at|on|after|in))?\s*[:=]?\s*/gi;
  for (let m = lead.exec(text); m; m = lead.exec(text)) {
    const rest = text.slice(lead.lastIndex, lead.lastIndex + 80);
    const iso = /^"?(\d{4}-\d\d-\d\d[T ]\d\d:\d\d(?::\d\d(?:\.\d+)?)?(?:Z|[+-]\d\d:?\d\d))/i.exec(rest);
    if (iso) return valid(Date.parse(iso[1].replace(' ', 'T')));

    const span = /^(?:\d+(?:\.\d+)?\s*(?:days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)(?![a-z])[\s,]*(?:and\s+)?)+/i.exec(rest.replace(/(\d)([dhms])(?=\d)/gi, '$1$2 '));
    if (span) {
      let ms = 0;
      for (const [, n, unit] of span[0].matchAll(/(\d+(?:\.\d+)?)\s*([dhms])/gi)) ms += Number(n) * UNIT_MS[unit.toLowerCase()];
      return valid(now + ms);
    }

    const clock = /^(?:(?:on\s+)?([a-z]{3})[a-z]*\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?(?:,|\s+at)?\s+)?(\d{1,2})(?::(\d\d))?(?::\d\d)?\s*(am|pm)?\b\s*(?:\(([\w+/-]+)\)|(UTC|GMT)\b)?/i.exec(rest);
    if (!clock || (!clock[5] && !clock[6])) continue;
    const month = clock[1] ? MONTHS.indexOf(clock[1].toLowerCase()) : -1;
    let hour = Number(clock[4]);
    if ((clock[1] && month < 0) || hour > (clock[6] ? 12 : 23)) continue;
    if (clock[6]) hour = (hour % 12) + (clock[6].toLowerCase() === 'pm' ? 12 : 0);
    const minute = Number(clock[5] ?? 0);
    try {
      const zone = clock[7] ?? clock[8] ?? timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
      const today = zoneParts(now, zone);
      if (month >= 0) {
        const at = fromZone(zone, Number(clock[3] ?? today.year), month, Number(clock[2]), hour, minute);
        // "Jan 2" said in December is next year's.
        return valid(at > now || clock[3] ? at : fromZone(zone, today.year + 1, month, Number(clock[2]), hour, minute));
      }
      const at = fromZone(zone, today.year, today.month - 1, today.day, hour, minute);
      // Just past is the limit that is ending now, not tomorrow's.
      if (at <= now && now - at < 600_000) return undefined;
      return valid(at > now ? at : fromZone(zone, today.year, today.month - 1, today.day + 1, hour, minute));
    } catch {
      return undefined; // unknown time zone
    }
  }
  return undefined;
}

/**
 * Diagnose an error that the provider or the engine's CLI reported itself. The
 * gateway acts on a quota only when it comes from here (source "provider").
 */
export function diagnoseProviderOutput(message, opts = {}) {
  const diagnostic = { ...classifyProviderError(message), source: 'provider' };
  const resetsAt = diagnostic.category === 'quota' ? opts.resetsAt ?? parseResetTime(message, opts) : undefined;
  return resetsAt ? { ...diagnostic, resets_at: resetsAt } : diagnostic;
}

/** What a CLI says last on stderr is why it stopped; the rest may quote tools. */
export function lastErrorLines(stderr, lines = 3) {
  return String(stderr ?? '').split('\n').map((l) => l.trim()).filter(Boolean).slice(-lines).join('\n').slice(-1000);
}

/**
 * Watch the output of one container attempt for the engine saying that its
 * limit is used up. Claude reports in stream-json, where what a tool printed
 * is a string inside a record and never a record itself.
 */
export function createQuotaWatch(engine, { now = Date.now } = {}) {
  let rejected = null;
  let result = null;
  return {
    line(raw) {
      if (engine !== 'claude' || !/"(?:rate_limit_event|result)"/.test(raw)) return;
      let ev;
      try { ev = JSON.parse(raw); } catch { return; }
      if (ev?.type === 'rate_limit_event') {
        const info = ev.rate_limit_info ?? {};
        rejected = info.status === 'rejected' && info.isUsingOverage !== true ? { resetsAt: Number(info.resetsAt) } : null;
      } else if (ev?.type === 'result') {
        result = { error: ev.is_error === true, text: typeof ev.result === 'string' ? ev.result : (ev.errors ?? []).join('\n') };
      }
    },
    /** @returns {{text: string, diagnostic: object}|null} for a failed attempt */
    verdict(stderr) {
      if (engine === 'claude' && result && !result.error) return null;
      const text = (engine === 'claude' && result?.text) || lastErrorLines(stderr);
      const at = rejected ? parseResetTime(`resets_at: ${rejected.resetsAt}`, { now: now() }) : undefined;
      const diagnostic = diagnoseProviderOutput(text, { now: now(), timeZone: 'UTC', resetsAt: at });
      if (diagnostic.category === 'quota') return { text, diagnostic };
      if (!rejected) return null;
      return {
        text: text || 'usage limit reached',
        diagnostic: { ...classifyProviderError('usage limit reached'), source: 'provider', ...(at ? { resets_at: at } : {}) },
      };
    },
  };
}
