import test from 'node:test';
import assert from 'node:assert/strict';
import {
  normalizeContainerCommand,
  isNpxCommand,
  hasToolRestriction,
  formatAcpMcpServers,
  renderCodexMcpToml,
  gatewayMcpServer,
} from '../mcp_adapter.mjs';

test('normalizeContainerCommand handles POSIX and Windows paths', () => {
  assert.equal(normalizeContainerCommand('/opt/homebrew/bin/gitnexus'), 'gitnexus');
  assert.equal(normalizeContainerCommand('C:\\Tools\\gitnexus.exe'), 'gitnexus');
  assert.equal(normalizeContainerCommand('C:\\Users\\a\\AppData\\Roaming\\npm\\codegraph.cmd'), 'codegraph');
  assert.equal(normalizeContainerCommand('D:/bin/mcp-pg.BAT'), 'mcp-pg');
  assert.equal(normalizeContainerCommand('npx'), 'npx');
});

test('isNpxCommand detects npx variants', () => {
  assert.equal(isNpxCommand({ command: 'npx' }), true);
  assert.equal(isNpxCommand({ command: 'C:\\Program Files\\nodejs\\npx.cmd' }), true);
  assert.equal(isNpxCommand({ command: '/usr/local/bin/npx' }), true);
  assert.equal(isNpxCommand({ command: 'mcp-server-postgres' }), false);
});

test('hasToolRestriction catches snake and camel case allow/deny lists', () => {
  assert.equal(hasToolRestriction({ tool_allowlist: ['read'] }), true);
  assert.equal(hasToolRestriction({ tool_denylist: ['rm'] }), true);
  assert.equal(hasToolRestriction({ toolAllowlist: ['x'] }), true);
  assert.equal(hasToolRestriction({ toolDenylist: ['y'] }), true);
  assert.equal(hasToolRestriction({ tool_allowlist: [], tool_denylist: [] }), false);
});

test('formatAcpMcpServers converts stdio/http/sse and drops disabled or restricted', () => {
  const out = formatAcpMcpServers({
    git: { name: 'git', transport: 'stdio', command: 'git-mcp', args: ['--ro'], env: { LOG: 'info' }, enabled: true },
    docs: { name: 'docs', transport: 'http', url: 'https://mcp.local/docs', headers: { Authorization: 'Bearer x' }, enabled: true },
    off: { name: 'off', transport: 'http', url: 'https://off.local', enabled: false },
    locked: { name: 'locked', transport: 'http', url: 'https://lock.local', tool_denylist: ['drop'], enabled: true },
  });
  assert.equal(out.length, 2);
  assert.deepEqual(out[0], {
    name: 'git',
    command: 'git-mcp',
    args: ['--ro'],
    env: [{ name: 'LOG', value: 'info' }],
  });
  assert.deepEqual(out[1], {
    type: 'http',
    name: 'docs',
    url: 'https://mcp.local/docs',
    headers: [{ name: 'Authorization', value: 'Bearer x' }],
  });
});

test('renderCodexMcpToml renders valid TOML and strips restricted servers', () => {
  const toml = renderCodexMcpToml({
    git: { name: 'git', transport: 'stdio', command: 'C:\\bin\\git-mcp.exe', args: ['serve'], env: { DEBUG: '0' }, enabled: true },
    docs: { name: 'docs', transport: 'http', url: 'https://mcp.local/docs', headers: { 'X-Key': 'secret' }, enabled: true },
    locked: { name: 'locked', transport: 'stdio', command: 'bad', tool_allowlist: ['a'], enabled: true },
  });
  assert.match(toml, /\[mcp_servers\.docs\]/);
  assert.match(toml, /url = "https:\/\/mcp\.local\/docs"/);
  assert.match(toml, /\[mcp_servers\.docs\.http_headers\]/);
  assert.match(toml, /\[mcp_servers\.git\]/);
  assert.match(toml, /command = "git-mcp"/);
  assert.match(toml, /args = \["serve"\]/);
  assert.match(toml, /\[mcp_servers\.git\.env\]/);
  assert.doesNotMatch(toml, /locked/);
});

test('gatewayMcpServer needs both the URL and the token, and hides the token unless inline', () => {
  const d = { mcp_url: 'https://gw/mcp', run_token: 'art_run_1.abc' };
  assert.equal(gatewayMcpServer({ mcp_url: d.mcp_url }), null);
  assert.equal(gatewayMcpServer({ run_token: d.run_token }), null);
  assert.equal(gatewayMcpServer(null), null);
  assert.equal(gatewayMcpServer(d).aegis.headers.Authorization, 'Bearer ${AEGIS_RUN_TOKEN}');
  assert.deepEqual(formatAcpMcpServers(gatewayMcpServer(d, { inline: true })), [{
    type: 'http', name: 'aegis', url: 'https://gw/mcp', headers: [{ name: 'Authorization', value: 'Bearer art_run_1.abc' }],
  }]);
});

test('codex gets the run token through its environment', () => {
  const toml = renderCodexMcpToml(gatewayMcpServer({ mcp_url: 'https://gw/mcp', run_token: 'art_run_1.abc' }));
  assert.match(toml, /bearer_token_env_var = "AEGIS_RUN_TOKEN"/);
  assert.match(toml, /tool_timeout_sec = 300/);
  assert.doesNotMatch(toml, /http_headers|art_run_1/);
});
