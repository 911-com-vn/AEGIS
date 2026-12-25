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
  if (/quota exceeded|free usage limit reached|usage limit reached|insufficient_quota|credit balance is too low|billing/i.test(text)) {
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
