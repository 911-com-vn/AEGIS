// node-daemon/test-fixtures/diagnostics_test.mjs — F17-Δ4 #3 tests
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { classifyProviderError, createQuotaWatch, isTelemetryExportDiagnostic, parseResetTime } from '../diagnostics.mjs';

test('classifies quota, rate_limit, auth, and model_unavailable errors accurately', () => {
  assert.equal(classifyProviderError('ERROR: Quota exceeded. Check your plan and billing details.').category, 'quota');
  assert.equal(classifyProviderError('Free usage limit reached.').category, 'quota');
  assert.equal(classifyProviderError('HTTP 429 Too Many Requests').retryable, true);
  assert.equal(classifyProviderError('HTTP 429 Too Many Requests').category, 'rate_limit');
  assert.equal(classifyProviderError('Not logged in. Run `codex login` or set CODEX_API_KEY.').category, 'auth');
  assert.equal(classifyProviderError('Incorrect API key provided').category, 'auth');
  assert.equal(classifyProviderError('Unknown model ID: foo-bar').category, 'model_unavailable');
});

test('classifies MCP errors separately from generic network/auth errors', () => {
  assert.equal(classifyProviderError('MCP server github returned HTTP 401 unauthorized').category, 'mcp_auth');
  assert.equal(classifyProviderError('MCP tool call timed out').category, 'mcp_timeout');
  assert.equal(classifyProviderError('MCP worker quit with HTTP 503 service unavailable').category, 'mcp_unavailable');
  assert.equal(classifyProviderError('MCP connection refused ECONNREFUSED').category, 'mcp_unreachable');
});

test('identifies telemetry export noise without masking AEGIS errors', () => {
  assert.equal(isTelemetryExportDiagnostic('opentelemetry BatchSpanProcessor failed'), true);
  assert.equal(classifyProviderError('OTLP exporter failed to flush').category, 'telemetry_noise');
  assert.equal(isTelemetryExportDiagnostic('aegis opentelemetry handler crashed'), false);
});

test('classifies disk guard errors', () => {
  assert.equal(classifyProviderError('insufficient disk space in /tmp').category, 'disk_space');
});

const NOW = Date.parse('2026-12-29T10:00:20Z');
const at = (text, timeZone = 'UTC') => parseResetTime(text, { now: NOW, timeZone });

test('reads when a limit resets, and drops what cannot be', () => {
  for (const [text, want] of [
    [`Claude AI usage limit reached|${NOW / 1000 + 3600}`, '2026-12-29T11:00:20.000Z'],
    ["You've hit your limit · resets 3pm (America/New_York)", '2026-12-29T20:00:00.000Z'],
    ["You've hit your weekly limit · resets Jan 2, 3:30am (Asia/Ho_Chi_Minh)", '2027-01-01T20:30:00.000Z'],
    ['usage limit. Try again at 9:15 AM.', '2026-12-30T09:15:00.000Z'],
    ['usage limit. Try again at Dec 30th, 2026 9:15 AM.', '2026-12-30T09:15:00.000Z'],
    ['usage limit. Try again in 2 days 3 hours 4 minutes.', '2026-12-31T13:04:20.000Z'],
    ['Your quota will reset after 1h2m3s.', '2026-12-29T11:02:23.000Z'],
    ['HTTP 402 (retry-after: 90)', '2026-12-29T10:01:50.000Z'],
    ['resets at 2026-12-29T12:00:00Z', '2026-12-29T12:00:00.000Z'],
    ['resets 10am', undefined], // twenty seconds ago
    ['resets at 2026-12-29T09:00:00Z', undefined],
    [`Claude AI usage limit reached|${NOW / 1000 + 9 * 86400}`, undefined],
    ['Try again in 30 days', undefined],
    ['resets 3pm (Not/AZone)', undefined],
    ['We reset 3 passwords and will retry 5 times', undefined],
    ['usage limit reached', undefined],
  ]) assert.equal(at(text), want, text);
});

test('newer wordings are a quota, and the word billing alone is not', () => {
  for (const text of ["You've hit your session limit · resets 3pm", 'You exceeded your current quota, please check your plan', 'deepseek HTTP 402: Insufficient Balance']) {
    assert.equal(classifyProviderError(text).category, 'quota', text);
  }
  assert.notEqual(classifyProviderError('cannot clone acme/billing-service').category, 'quota');
});

const json = (v) => JSON.stringify(v);
const LIMIT = json({ type: 'rate_limit_event', rate_limit_info: { status: 'rejected', resetsAt: NOW / 1000 + 7200, rateLimitType: 'five_hour' } });
const watched = (engine, lines, stderr) => {
  const w = createQuotaWatch(engine, { now: () => NOW });
  lines.forEach((l) => w.line(l));
  return w.verdict(stderr);
};

test('a claude run is out of quota when its own records say so', () => {
  const v = watched('claude', [LIMIT, json({ type: 'result', is_error: true, result: "You've hit your limit · resets 9pm" })]);
  assert.deepEqual([v.diagnostic.category, v.diagnostic.source, v.diagnostic.resets_at], ['quota', 'provider', '2026-12-29T12:00:20.000Z']);
  assert.equal(watched('claude', [LIMIT]).diagnostic.resets_at, '2026-12-29T12:00:20.000Z');
});

test('what a tool or the model printed is not the provider speaking', () => {
  assert.equal(watched('claude', [
    json({ type: 'user', message: { content: [{ type: 'tool_result', content: `usage limit reached ${LIMIT}` }] } }),
    json({ type: 'assistant', message: { content: [{ type: 'text', text: 'usage limit reached' }] } }),
    json({ type: 'result', is_error: true, result: 'API Error: 500' }),
  ]), null);
  assert.equal(watched('claude', [json({ type: 'result', is_error: false, result: 'usage limit reached' })], 'usage limit reached'), null);
  assert.equal(watched('codex', ['usage limit reached'], 'usage limit reached\nran 3 tests\nok\npanic: index\nexit'), null);
  assert.equal(watched('codex', [], "work\nERROR: You've hit your usage limit. Try again in 3 hours.").diagnostic.resets_at, '2026-12-29T13:00:20.000Z');
  assert.equal(watched('claude', [LIMIT, json({ type: 'rate_limit_event', rate_limit_info: { status: 'allowed' } })], 'killed'), null);
});
