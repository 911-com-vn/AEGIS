// node-daemon/claude_staging.mjs — keep the in-container Claude config in
// sync with the host Mac (arch §15.3).
//
// The worker container mounts a STAGING copy of the host Claude config
// (not ~/.claude.json directly) because:
//   1. ~/.claude.json is 0600 on the host — container uid 10001 cannot read it
//   2. host commands are absolute (/opt/homebrew/bin/gitnexus); inside the
//      container the same server lives on PATH (/usr/local/bin/gitnexus)
//   3. container-only MCP servers (the two postgres servers) are added here
//
// Regenerating the staging on EVERY dispatch means an MCP server added on the
// Mac is picked up by the next run — no daemon restart and no "restart Claude
// Code" step is required, because each run is a fresh container + fresh
// `claude` process anyway.
//
// "Restart Claude Code in the container" is therefore a no-op concept: the
// container runs `node /app/agent-run.mjs` once and exits. A new dispatch is
// the restart.

import { readFileSync, writeFileSync, mkdirSync, existsSync } from 'node:fs';
import { join } from 'node:path';
import { homedir } from 'node:os';

/** Host Claude home (default ~/.claude); overridable for tests. */
export function hostClaudeHome(env = process.env) {
  return env.AEGIS_CLAUDE_HOST_HOME || join(homedir(), '.claude');
}

/** Host .claude.json path (default ~/.claude.json); overridable for tests. */
export function hostClaudeJson(env = process.env) {
  return env.AEGIS_CLAUDE_JSON || join(homedir(), '.claude.json');
}

/** Staging dir mounted read-only into the container. */
export function stageDir(env = process.env) {
  return env.AEGIS_CLAUDE_STAGE || '/tmp/aegis-claude';
}

/**
 * Rewrite MCP commands so they resolve inside the container.`` Absolute host
 * paths (/opt/homebrew/...) do not exist in the worker image; the same MCP
 * servers are installed there on PATH.
 */
export function containerizeMcpServers(mcpServers) {
  const out = {};
  for (const [name, cfg] of Object.entries(mcpServers || {})) {
    const next = { ...cfg };
    if (typeof next.command === 'string' && next.command.startsWith('/')) {
      next.command = next.command.split('/').pop();
    }
    out[name] = next;
  }
  return out;
}

/** MCP servers that exist only inside the container (npx-based, npm image). */
export const CONTAINER_ONLY_MCP = Object.freeze({
  'postgres-mcp-911sd': {
    type: 'stdio',
    // Direct bin (installed in the worker image), NOT `npx -y <pkg>`: npx
    // resolves/downloads from the registry first, which under the container's
    // --read-only rootfs stalls past Claude Code's MCP startup window and the
    // server is silently dropped for that run.
    command: 'mcp-server-postgres',
    args: ['postgresql://postgres:<redacted>@<db-host>:5432/<db>'],
    env: {},
  },
  'postgres-mcp': {
    type: 'stdio',
    command: 'mcp-server-postgres',
    args: ['postgresql://postgres:<redacted>@<db-host>:5432/<db>'],
    env: {},
  },
});

/**
 * Merge host MCP servers (containerized) with the container-only ones.
 * @returns the full mcpServers map for the container.
 */
export function mergedMcpServers(hostMcpServers) {
  return { ...containerizeMcpServers(hostMcpServers), ...CONTAINER_ONLY_MCP };
}

/**
 * Regenerate the staging files from the host config. Idempotent and safe to
 * call before every container spawn. Returns the mount spec used by
 * `buildAgentRunArgs`.
 *
 * @param {{env?: object, log?: Function}} [opts]
 * @returns {{mount: string, mcpServers: string[], synced: boolean}}
 */
export function syncClaudeStaging(opts = {}) {
  const env = opts.env || process.env;
  const log = opts.log || (() => {});
  const stage = stageDir(env);
  const home = hostClaudeHome(env);
  const claudeJsonPath = hostClaudeJson(env);
  const settingsPath = join(home, 'settings.json');

  mkdirSync(stage, { recursive: true });

  // 1. .claude.json — copy host doc, then containerize its MCP command paths.
  let mcpSource = {};
  if (existsSync(claudeJsonPath)) {
    const doc = JSON.parse(readFileSync(claudeJsonPath, 'utf8'));
    mcpSource = doc.mcpServers || {};
    doc.mcpServers = mergedMcpServers(mcpSource);
    writeFileSync(join(stage, 'claude.json'), JSON.stringify(doc, null, 2), { mode: 0o644 });
  }

  // 2. settings.json — host settings + the full container MCP catalog, so
  //    Claude Code finds servers either way it resolves them.
  if (existsSync(settingsPath)) {
    const s = JSON.parse(readFileSync(settingsPath, 'utf8'));
    s.mcpServers = mergedMcpServers(mcpSource);
    writeFileSync(join(stage, 'settings.json'), JSON.stringify(s, null, 2), { mode: 0o644 });
  }

  const mount = [
    `${home}:/home/agent/.claude:ro`,
    `${stage}/claude.json:/home/agent/.claude.json:ro`,
    `${stage}/settings.json:/home/agent/.claude/settings.json:ro`,
  ].join('|');

  const mcpServers = Object.keys(mergedMcpServers(mcpSource));
  log(`aegis-node: claude staging synced (${mcpServers.length} MCP servers: ${mcpServers.join(', ')})`);
  return { mount, mcpServers, synced: true };
}
