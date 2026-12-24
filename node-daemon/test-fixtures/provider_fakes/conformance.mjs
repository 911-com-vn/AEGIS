// node-daemon/test-fixtures/provider_fakes/conformance.mjs — F17-Δ18 #291:
// Zero-token offline ACP provider conformance scenarios adapted from OpenBot
// scripts/provider-fakes/agents/conformance.ts.

import test from 'node:test';
import assert from 'node:assert/strict';

export function classifyAcpFakeOutcome(scenario) {
  switch (scenario.kind) {
    case 'acp-cut-answer':
      return { ok: false, reason: 'truncated_answer', retryable: true };
    case 'expired-token':
      return { ok: false, reason: 'auth_expired', retryable: false };
    case 'mcp-load-failure':
      return { ok: true, warning: 'mcp_degraded', retryable: false };
    case 'empty-reply':
      return { ok: false, reason: 'empty_answer', retryable: true };
    case 'workspace-trust':
      return { ok: false, reason: 'trust_required', retryable: false };
    default:
      return { ok: true, retryable: false };
  }
}

export function safeParseNdjsonLine(line, maxBytes = 1024 * 1024) {
  if (Buffer.byteLength(line, 'utf8') > maxBytes) {
    return { ok: false, error: 'oversized_record', bytes: Buffer.byteLength(line, 'utf8') };
  }
  try {
    return { ok: true, value: JSON.parse(line) };
  } catch (err) {
    return { ok: false, error: 'invalid_json', detail: err.message };
  }
}

test('provider fakes conformance matrix (#291)', () => {
  assert.equal(classifyAcpFakeOutcome({ kind: 'acp-cut-answer' }).reason, 'truncated_answer');
  assert.equal(classifyAcpFakeOutcome({ kind: 'expired-token' }).retryable, false);
  assert.equal(classifyAcpFakeOutcome({ kind: 'mcp-load-failure' }).ok, true);
  assert.equal(classifyAcpFakeOutcome({ kind: 'empty-reply' }).reason, 'empty_answer');
  assert.equal(classifyAcpFakeOutcome({ kind: 'workspace-trust' }).reason, 'trust_required');
  assert.equal(safeParseNdjsonLine('x'.repeat(200), 64).error, 'oversized_record');
  assert.equal(safeParseNdjsonLine('{"ok":true}', 64).ok, true);
});
