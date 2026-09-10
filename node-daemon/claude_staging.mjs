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

import { readFileSync, writeFileSync, mkdirSync, existsSync, statSync, chmodSync } from 'node:fs';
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

/**
 * MCP servers that exist ONLY inside the container, supplied by the DEPLOYMENT
 * and never hard-coded here: core code must not carry org-specific names or
 * connection strings (T9 lint, arch F0).
 *
 * Sources, first match wins:
 *   - `AEGIS_CONTAINER_MCP`      inline JSON
 *   - `AEGIS_CONTAINER_MCP_FILE` path to a JSON file
 * Both hold `{ "<serverName>": { command, args, env? } }`.
 *
 * Use the **installed bin** (e.g. `mcp-server-postgres`) rather than
 * `npx -y <pkg>`: npx resolves against the registry first, and under the
 * container's `--read-only` rootfs that stalls past the agent's MCP startup
 * window, so the server is silently dropped for the run (lessons §4.1).
 *
 * @param {object} [env]
 * @returns {Record<string, object>}
 */
export function containerOnlyMcpServers(env = process.env) {
  const inline = env.AEGIS_CONTAINER_MCP;
  const file = env.AEGIS_CONTAINER_MCP_FILE;
  try {
    if (inline && inline.trim()) return JSON.parse(inline);
    if (file && existsSync(file)) return JSON.parse(readFileSync(file, 'utf8'));
  } catch (err) {
    throw new Error(`claude-staging: cannot parse container MCP config: ${err.message}`);
  }
  return {};
}

/**
 * Merge host MCP servers (containerized) with the deployment-supplied
 * container-only ones.
 * @param {object} hostMcpServers
 * @param {object} [extra] deployment-supplied servers
 * @returns the full mcpServers map for the container.
 */
export function mergedMcpServers(hostMcpServers, extra = {}) {
  return { ...containerizeMcpServers(hostMcpServers), ...extra };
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
  // The container's uid 10001 has no passwd entry, so only the "other" bits
  // count. A pre-existing staging dir may be 0700 (e.g. created by mkdtemp),
  // which mounts fine and then fails to read — force the mode here.
  try {
    chmodSync(stage, 0o755);
  } catch { /* best effort: verifyStagingReadability reports it */ }

  // Deployment-supplied container-only servers (never hard-coded in core code).
  const extra = opts.extraMcpServers ?? containerOnlyMcpServers(env);

  // 1. .claude.json — copy host doc, then containerize its MCP command paths.
  let mcpSource = {};
  if (existsSync(claudeJsonPath)) {
    const doc = JSON.parse(readFileSync(claudeJsonPath, 'utf8'));
    mcpSource = doc.mcpServers || {};
    doc.mcpServers = mergedMcpServers(mcpSource, extra);
    writeFileSync(join(stage, 'claude.json'), JSON.stringify(doc, null, 2), { mode: 0o644 });
  }

  // 2. settings.json — host settings + the full container MCP catalog, so
  //    Claude Code finds servers either way it resolves them.
  if (existsSync(settingsPath)) {
    const s = JSON.parse(readFileSync(settingsPath, 'utf8'));
    s.mcpServers = mergedMcpServers(mcpSource, extra);
    writeFileSync(join(stage, 'settings.json'), JSON.stringify(s, null, 2), { mode: 0o644 });
  }

  const mount = [
    `${home}:/home/agent/.claude:ro`,
    `${stage}/claude.json:/home/agent/.claude.json:ro`,
    `${stage}/settings.json:/home/agent/.claude/settings.json:ro`,
  ].join('|');

  const mcpServers = Object.keys(mergedMcpServers(mcpSource, extra));
  log(`aegis-node: claude staging synced (${mcpServers.length} MCP servers: ${mcpServers.join(', ')})`);
  return { mount, mcpServers, synced: true };
}

/**
 * Predict whether the container uid (10001) can actually READ the staged
 * config. A successful bind mount is NOT proof of readability: the host
 * `~/.claude.json` is 0600, which mounts fine and then fails with EACCES
 * inside the container (lessons §3.2).
 *
 * Only the POSIX "other" bits matter, because uid 10001 has no matching entry
 * in the container's passwd file.
 *
 * @param {{env?: object}} [opts]
 * @returns {{ok: boolean, problems: string[], checked: string[]}}
 */
export function verifyStagingReadability(opts = {}) {
  const env = opts.env || process.env;
  const stage = stageDir(env);
  const home = hostClaudeHome(env);
  const problems = [];
  const checked = [];

  const need = (path, bit, what) => {
    try {
      const st = statSync(path);
      checked.push(path);
      if ((st.mode & bit) === 0) {
        problems.push(`${what}: ${path} (mode ${(st.mode & 0o777).toString(8)})`);
      }
    } catch (err) {
      problems.push(`${what}: ${path} — ${err.code ?? err.message}`);
    }
  };

  // The container user must be able to ENTER these directories (x for other)…
  need(stage, 0o001, 'staging dir not traversable by container uid 10001');
  need(home, 0o001, 'host claude home not traversable by container uid 10001');
  // …and READ every file that gets mounted (r for other).
  need(join(stage, 'claude.json'), 0o004, 'staged claude.json not world-readable');
  need(join(stage, 'settings.json'), 0o004, 'staged settings.json not world-readable');
  need(join(home, 'settings.json'), 0o004, 'host settings.json not world-readable');

  return { ok: problems.length === 0, problems, checked };
}
