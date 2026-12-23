// node-daemon/test-fixtures/diagnostics_test.mjs — F17-Δ4 #3 tests
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { classifyProviderError, isTelemetryExportDiagnostic } from '../diagnostics.mjs';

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
