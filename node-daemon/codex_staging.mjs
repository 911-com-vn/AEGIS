// node-daemon/codex_staging.mjs — stage Codex config.toml (MCP servers) and
// host skill directories (~/.agents/skills, ~/.codex/skills) for container runs.
// Mirrors claude_staging.mjs so Codex containers inherit MCP and skills from
// both the host and Gateway/Factory SSOT dispatches.

import { readFileSync, writeFileSync, mkdirSync, existsSync, chmodSync, renameSync } from 'node:fs';
import { join } from 'node:path';
import { homedir, tmpdir } from 'node:os';
import { dockerMountList } from './docker_path.mjs';
import { containerizeMcpServers, containerOnlyMcpServers } from './claude_staging.mjs';
import { isNpxCommand, renderCodexMcpToml } from './mcp_adapter.mjs';

const MANAGED_BEGIN = '# BEGIN AEGIS MANAGED MCP';
const MANAGED_END = '# END AEGIS MANAGED MCP';

export function hostCodexHome(env = process.env) {
  return env.AEGIS_CODEX_HOST_HOME || join(homedir(), '.codex');
}

export function hostAgentsSkillsDir(env = process.env) {
  return env.AEGIS_AGENTS_SKILLS_DIR || join(homedir(), '.agents', 'skills');
}

export function codexStageDir(env = process.env) {
  return env.AEGIS_CODEX_STAGE || (process.platform === 'win32' ? join(tmpdir(), 'aegis-codex') : '/tmp/aegis-codex');
}

function stripManagedBlock(toml) {
  const start = toml.indexOf(MANAGED_BEGIN);
  const end = toml.indexOf(MANAGED_END);
  if (start < 0 || end < start) return toml.trimEnd();
  const before = toml.slice(0, start).trimEnd();
  const after = toml.slice(end + MANAGED_END.length).trimStart();
  return [before, after].filter(Boolean).join('\n\n');
}

/**
 * Regenerate the Codex staging config.toml and skill mount list before every
 * container spawn. Safe and idempotent.
 *
 * @param {{env?: object, log?: Function, extraMcpServers?: object}} [opts]
 * @returns {{mount: string, mcpServers: string[], skillsMounted: string[], synced: boolean}}
 */
export function syncCodexStaging(opts = {}) {
  const env = opts.env || process.env;
  const log = opts.log || (() => {});
  const stage = codexStageDir(env);
  const codexHome = hostCodexHome(env);
  const hostConfigPath = join(codexHome, 'config.toml');
  const hostSkills = hostAgentsSkillsDir(env);
  const hostCodexSkills = join(codexHome, 'skills');

  mkdirSync(stage, { recursive: true });
  try {
    chmodSync(stage, 0o755);
  } catch { /* best effort on Windows */ }

  const rawExtra = { ...containerOnlyMcpServers(env), ...(opts.extraMcpServers || {}) };
  const merged = containerizeMcpServers(rawExtra);
  const npxWarnings = Object.entries(merged)
    .filter(([, cfg]) => isNpxCommand(cfg))
    .map(([name]) => name);
  if (npxWarnings.length > 0) {
    log(`aegis-node: WARNING codex MCP server(s) use npx under --read-only rootfs and may stall: ${npxWarnings.join(', ')}`);
  }

  let baseToml = '';
  if (existsSync(hostConfigPath)) {
    baseToml = stripManagedBlock(readFileSync(hostConfigPath, 'utf8'));
  }

  const mcpBlock = renderCodexMcpToml(merged);
  const parts = [];
  if (baseToml) parts.push(baseToml);
  if (mcpBlock) {
    parts.push(`${MANAGED_BEGIN}\n${mcpBlock}\n${MANAGED_END}`);
  }
  const finalToml = parts.length > 0 ? parts.join('\n\n') + '\n' : '';

  const target = join(stage, 'config.toml');
  const tmp = `${target}.tmp-${process.pid}`;
  writeFileSync(tmp, finalToml, { encoding: 'utf8', mode: 0o644 });
  renameSync(tmp, target);
  try {
    chmodSync(target, 0o644);
  } catch { /* best effort */ }

  const mounts = [`${stage}/config.toml:/home/agent/.codex/config.toml:ro`];
  const skillsMounted = [];
  if (existsSync(hostSkills)) {
    mounts.push(`${hostSkills}:/home/agent/.agents/skills:ro`);
    skillsMounted.push('.agents/skills');
  }
  if (existsSync(hostCodexSkills)) {
    mounts.push(`${hostCodexSkills}:/home/agent/.codex/skills:ro`);
    skillsMounted.push('.codex/skills');
  }

  const mount = dockerMountList(mounts.join('|'), {
    platform: env.AEGIS_DOCKER_PLATFORM || process.platform,
  });
  const mcpServers = Object.keys(merged).sort();
  log(`aegis-node: codex staging synced (${mcpServers.length} MCP servers${mcpServers.length ? ': ' + mcpServers.join(', ') : ''}; skills=${skillsMounted.join(',') || 'none'})`);
  return { mount, mcpServers, skillsMounted, synced: true };
}
