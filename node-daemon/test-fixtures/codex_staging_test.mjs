import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { syncCodexStaging } from '../codex_staging.mjs';

test('syncCodexStaging preserves host config, renders managed MCP, mounts skills idempotently', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-codex-stage-'));
  try {
    const codexHome = join(root, 'codex-home');
    const agentsSkills = join(root, 'agents-skills');
    const stage = join(root, 'stage');
    mkdirSync(codexHome, { recursive: true });
    mkdirSync(join(codexHome, 'skills'), { recursive: true });
    mkdirSync(agentsSkills, { recursive: true });
    writeFileSync(join(codexHome, 'config.toml'), 'model = "o4-mini"\n', 'utf8');

    const env = {
      AEGIS_CODEX_HOST_HOME: codexHome,
      AEGIS_AGENTS_SKILLS_DIR: agentsSkills,
      AEGIS_CODEX_STAGE: stage,
      AEGIS_DOCKER_PLATFORM: 'linux',
    };
    const logs = [];
    const extra = {
      codegraph: { name: 'codegraph', transport: 'stdio', command: 'C:\\npm\\codegraph.cmd', args: ['mcp'], enabled: true },
      npx_srv: { name: 'npx_srv', transport: 'stdio', command: 'npx', args: ['-y', 'foo'], enabled: true },
      restricted: { name: 'restricted', transport: 'http', url: 'https://r.local', tool_denylist: ['x'], enabled: true },
    };

    const r1 = syncCodexStaging({ env, log: (m) => logs.push(m), extraMcpServers: extra });
    const r2 = syncCodexStaging({ env, log: (m) => logs.push(m), extraMcpServers: extra });
    assert.equal(r1.synced, true);
    assert.deepEqual(r1.skillsMounted, ['.agents/skills', '.codex/skills']);
    assert.deepEqual(r1.mcpServers, ['codegraph', 'npx_srv']);
    assert.equal(r1.mount, r2.mount);

    const toml = readFileSync(join(stage, 'config.toml'), 'utf8');
    assert.match(toml, /model = "o4-mini"/);
    assert.match(toml, /command = "codegraph"/);
    assert.doesNotMatch(toml, /restricted/);
    assert.equal((toml.match(/# BEGIN AEGIS MANAGED MCP/g) || []).length, 1);
    assert.match(r1.mount, /\/home\/agent\/\.codex\/config\.toml:ro/);
    assert.match(r1.mount, /\/home\/agent\/\.agents\/skills:ro/);
    assert.match(r1.mount, /\/home\/agent\/\.codex\/skills:ro/);
    assert.ok(logs.some((l) => l.includes('WARNING') && l.includes('npx_srv')));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
