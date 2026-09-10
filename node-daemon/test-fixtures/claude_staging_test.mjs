// node-daemon/test-fixtures/claude_staging_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, readFileSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import {
  containerizeMcpServers,
  mergedMcpServers,
  syncClaudeStaging,
  CONTAINER_ONLY_MCP,
} from '../claude_staging.mjs';

test('containerizeMcpServers rewrites absolute host commands to PATH names', () => {
  const out = containerizeMcpServers({
    gitnexus: { command: '/opt/homebrew/bin/gitnexus', args: ['mcp'] },
    codegraph: { type: 'stdio', command: 'codegraph', args: ['serve', '--mcp'] },
    mobbin: { type: 'http', url: 'https://api.mobbin.com/mcp' },
  });
  assert.equal(out.gitnexus.command, 'gitnexus');
  assert.equal(out.gitnexus.args[0], 'mcp');
  assert.equal(out.codegraph.command, 'codegraph');
  assert.equal(out.mobbin.url, 'https://api.mobbin.com/mcp');
});

test('mergedMcpServers adds the container-only postgres servers', () => {
  const merged = mergedMcpServers({ gitnexus: { command: '/opt/homebrew/bin/gitnexus' } });
  assert.deepEqual(
    Object.keys(merged).sort(),
    ['codegraph', 'gitnexus', 'mobbin', 'postgres-mcp', 'postgres-mcp-911sd'].filter((k) => k in merged).sort(),
  );
  assert.ok(merged['postgres-mcp-911sd'], 'missing postgres-mcp-911sd');
  assert.ok(merged['postgres-mcp'], 'missing postgres-mcp');
  assert.equal(merged.gitnexus.command, 'gitnexus');
  assert.deepEqual(Object.keys(CONTAINER_ONLY_MCP), ['postgres-mcp-911sd', 'postgres-mcp']);
});

test('syncClaudeStaging writes staging files and returns 3 read-only mounts', () => {
  const home = mkdtempSync(join(tmpdir(), 'aegis-claude-home-'));
  const stage = mkdtempSync(join(tmpdir(), 'aegis-claude-stage-'));
  const claudeJson = join(home, '..', 'claude.json');
  writeFileSync(join(home, 'settings.json'), JSON.stringify({ env: { ANTHROPIC_BASE_URL: 'x' } }));
  writeFileSync(claudeJson, JSON.stringify({
    mcpServers: { gitnexus: { command: '/opt/homebrew/bin/gitnexus', args: ['mcp'] } },
  }));

  const res = syncClaudeStaging({
    env: { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_JSON: claudeJson, AEGIS_CLAUDE_STAGE: stage },
  });

  assert.ok(existsSync(join(stage, 'claude.json')), 'staging claude.json missing');
  assert.ok(existsSync(join(stage, 'settings.json')), 'staging settings.json missing');

  const staged = JSON.parse(readFileSync(join(stage, 'claude.json'), 'utf8'));
  assert.equal(staged.mcpServers.gitnexus.command, 'gitnexus');
  assert.ok(staged.mcpServers['postgres-mcp-911sd']);

  const mounts = res.mount.split('|');
  assert.equal(mounts.length, 3, 'expected 3 mounts');
  assert.ok(mounts.every((m) => m.endsWith(':ro')), 'all mounts must be read-only');
  assert.ok(mounts[0].startsWith(home + ':/home/agent/.claude'));
  assert.ok(mounts[1].includes('/home/agent/.claude.json'));
  assert.ok(res.mcpServers.includes('postgres-mcp'));
});
