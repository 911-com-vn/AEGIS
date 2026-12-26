// node-daemon/test-fixtures/claude_staging_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, readFileSync, existsSync, chmodSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { gatewayMcpServer } from '../mcp_adapter.mjs';
import {
  containerizeMcpServers,
  containerOnlyMcpServers,
  mergedMcpServers,
  syncClaudeStaging,
  verifyStagingReadability,
} from '../claude_staging.mjs';

test('containerizeMcpServers rewrites absolute host commands to PATH names', () => {
  const out = containerizeMcpServers({
    gitnexus: { command: '/opt/homebrew/bin/gitnexus', args: ['mcp'] },
    codegraph: { type: 'stdio', command: 'codegraph', args: ['serve', '--mcp'] },
    mobbin: { type: 'http', url: 'https://example.invalid/mcp' },
  });
  assert.equal(out.gitnexus.command, 'gitnexus');
  assert.equal(out.gitnexus.args[0], 'mcp');
  assert.equal(out.codegraph.command, 'codegraph');
  assert.equal(out.mobbin.url, 'https://example.invalid/mcp');
});

test('containerOnlyMcpServers comes from the deployment, never from core code', () => {
  // Default: nothing. Core code must not carry org-specific servers (T9).
  assert.deepEqual(containerOnlyMcpServers({}), {});

  const inline = { 'pg-a': { command: 'mcp-server-postgres', args: ['postgresql://x/y'] } };
  assert.deepEqual(containerOnlyMcpServers({ AEGIS_CONTAINER_MCP: JSON.stringify(inline) }), inline);

  const stage = mkdtempSync(join(tmpdir(), 'aegis-mcp-cfg-'));
  const file = join(stage, 'mcp.json');
  writeFileSync(file, JSON.stringify(inline));
  assert.deepEqual(containerOnlyMcpServers({ AEGIS_CONTAINER_MCP_FILE: file }), inline);

  // Inline wins over file.
  assert.deepEqual(
    containerOnlyMcpServers({ AEGIS_CONTAINER_MCP: JSON.stringify(inline), AEGIS_CONTAINER_MCP_FILE: file }),
    inline,
  );
});

test('containerOnlyMcpServers rejects malformed deployment config loudly', () => {
  assert.throws(
    () => containerOnlyMcpServers({ AEGIS_CONTAINER_MCP: '{not json' }),
    /cannot parse container MCP config/,
  );
});

test('mergedMcpServers overlays deployment servers on containerized host servers', () => {
  const merged = mergedMcpServers(
    { gitnexus: { command: '/opt/homebrew/bin/gitnexus' } },
    { 'pg-a': { command: 'mcp-server-postgres', args: ['postgresql://x/y'] } },
  );
  assert.equal(merged.gitnexus.command, 'gitnexus');
  assert.ok(merged['pg-a']);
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
    env: { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_JSON: claudeJson, AEGIS_CLAUDE_STAGE: stage, AEGIS_DOCKER_PLATFORM: 'linux' },
    extraMcpServers: { 'pg-a': { command: 'mcp-server-postgres', args: ['postgresql://x/y'] } },
  });

  assert.ok(existsSync(join(stage, 'claude.json')), 'staging claude.json missing');
  assert.ok(existsSync(join(stage, 'settings.json')), 'staging settings.json missing');

  const staged = JSON.parse(readFileSync(join(stage, 'claude.json'), 'utf8'));
  assert.equal(staged.mcpServers.gitnexus.command, 'gitnexus');
  assert.ok(staged.mcpServers['pg-a'], 'deployment MCP server must be merged in');

  const mounts = res.mount.split('|');
  assert.equal(mounts.length, 3, 'expected 3 mounts');
  assert.ok(mounts.every((m) => m.endsWith(':ro')), 'all mounts must be read-only');
  assert.ok(mounts[0].startsWith(home + ':/home/agent/.claude'));
  assert.ok(mounts[1].includes('/home/agent/.claude.json'));
  assert.ok(res.mcpServers.includes('pg-a'));
});

test('verifyStagingReadability predicts what container uid 10001 can read', {
  skip: process.platform === 'win32' && 'NTFS does not expose POSIX mode bits; mode 0600 cannot be simulated on Windows',
}, () => {
  const home = mkdtempSync(join(tmpdir(), 'aegis-perm-home-'));
  const stage = mkdtempSync(join(tmpdir(), 'aegis-perm-stage-'));
  const claudeJson = join(home, '..', 'claude.json');
  writeFileSync(join(home, 'settings.json'), '{}');
  writeFileSync(claudeJson, '{}');

  const env = { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_JSON: claudeJson, AEGIS_CLAUDE_STAGE: stage, AEGIS_DOCKER_PLATFORM: 'linux' };
  // mkdtemp gives 0700; the operator's real ~/.claude is world-traversable.
  chmodSync(home, 0o755);
  syncClaudeStaging({ env, extraMcpServers: {} });

  // 0644 staging files + traversable dirs ⇒ readable by uid 10001.
  assert.equal(verifyStagingReadability({ env }).ok, true);

  // The failure that actually bit us: a 0600 config, like the real
  // ~/.claude.json. The mount still succeeds — only the read fails.
  chmodSync(join(stage, 'claude.json'), 0o600);
  const bad = verifyStagingReadability({ env });
  assert.equal(bad.ok, false);
  assert.ok(
    bad.problems.some((p) => p.includes('claude.json') && p.includes('600')),
    `expected a mode-600 problem, got: ${bad.problems.join('; ')}`,
  );
});

test('the gateway MCP server is allowed without a prompt, and its token is not written', () => {
  const home = mkdtempSync(join(tmpdir(), 'aegis-gw-mcp-'));
  const settings = join(home, 'settings.json');
  writeFileSync(settings, JSON.stringify({ permissions: { allow: ['Read'], deny: ['WebFetch'] } }));
  const env = { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_JSON: join(home, 'absent.json'), AEGIS_CLAUDE_STAGE: join(home, 'stage'), HOME: home };
  const stage = (extraMcpServers) => {
    const { mount } = syncClaudeStaging({ env, extraMcpServers });
    const read = (name) => readFileSync(mount.split('|').find((m) => m.includes(`/${name}:`)).split(':')[0], 'utf8');
    return [JSON.parse(read('claude.json')), JSON.parse(read('settings.json'))];
  };
  const [doc, conf] = stage(gatewayMcpServer({ mcp_url: 'https://gw/mcp', run_token: 'art_run_1.abc' }));
  assert.equal(doc.mcpServers.aegis.url, 'https://gw/mcp');
  assert.deepEqual(conf.permissions, { allow: ['Read', 'mcp__aegis'], deny: ['WebFetch'] });
  assert.ok(!JSON.stringify([doc, conf]).includes('art_run_1'));
  // Another server that happens to have the name gets no such trust.
  assert.deepEqual(stage({ aegis: { type: 'http', url: 'https://x' } })[1].permissions.allow, ['Read']);
});
