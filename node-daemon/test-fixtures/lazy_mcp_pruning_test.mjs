import test from 'node:test';
import assert from 'node:assert/strict';
import { mergedMcpServers, pruneMcpServersByProfile, resolveMcpProfile } from '../claude_staging.mjs';

const SAMPLE_SERVERS = {
  'aegis-gateway': { command: 'node', args: ['mcp.mjs'] },
  gitnexus: { command: 'gitnexus', args: ['mcp'] },
  codegraph: { command: 'codegraph', args: ['serve'] },
  postgres: { command: 'mcp-server-postgres', args: [] },
  'chrome-devtools': { command: 'chrome-devtools-mcp', args: [] },
};

test('resolveMcpProfile defaults to full and selects minimal for compact/quick tasks', () => {
  assert.equal(resolveMcpProfile({}), 'full');
  assert.equal(resolveMcpProfile({ compactContext: true }), 'minimal');
  assert.equal(resolveMcpProfile({ contextKind: 'quick_fix' }), 'minimal');
  assert.equal(resolveMcpProfile({ profile: 'readonly_fast' }), 'minimal');
  assert.equal(resolveMcpProfile({ mcpProfile: 'standard', compactContext: true }), 'standard');
});

test('pruneMcpServersByProfile trims heavy MCP servers on minimal and standard profiles', () => {
  const minimal = pruneMcpServersByProfile(SAMPLE_SERVERS, { profile: 'minimal' });
  assert.deepEqual(Object.keys(minimal), ['aegis-gateway']);

  const standard = pruneMcpServersByProfile(SAMPLE_SERVERS, { profile: 'standard' });
  assert.deepEqual(Object.keys(standard).sort(), ['aegis-gateway', 'codegraph', 'gitnexus']);

  const full = mergedMcpServers(SAMPLE_SERVERS, {}, { mcpProfile: 'full' });
  assert.equal(Object.keys(full).length, 5);

  const minimalWithOverride = pruneMcpServersByProfile(SAMPLE_SERVERS, {
    profile: 'minimal',
    allowServers: ['postgres'],
  });
  assert.deepEqual(Object.keys(minimalWithOverride).sort(), ['aegis-gateway', 'postgres']);
});
