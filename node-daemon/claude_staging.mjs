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

import { readFileSync, mkdirSync, existsSync, statSync, chmodSync, accessSync, constants as fsConstants } from 'node:fs';
import { join } from 'node:path';
import { homedir, tmpdir } from 'node:os';
import { planDispatch } from './interceptors/select.mjs';
import { dockerMountList } from './docker_path.mjs';
import { worktreeEnvPaths } from './worktree.mjs';
import { writeAtomicJson } from './atomic_json.mjs';
import { windowsUserOnlyAclCommand } from './arch_p0_wave_k.mjs';
import { hasToolRestriction, isNpxCommand, normalizeContainerCommand, RUN_TOKEN_ENV } from './mcp_adapter.mjs';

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
  if (env.AEGIS_CLAUDE_STAGE) return env.AEGIS_CLAUDE_STAGE;
  if ((env.AEGIS_WORKTREE_ISOLATE === '1' || env.AEGIS_WORKTREE_ISOLATE === 'true') && env.AEGIS_WORKTREE_PATH) {
    return worktreeEnvPaths({
      worktreePath: env.AEGIS_WORKTREE_PATH,
      nodeId: env.AEGIS_NODE_ID || 'default',
      baseStateDir: env.AEGIS_WORKTREE_STATE_DIR,
    }).stageDir;
  }
  return process.platform === 'win32' ? join(tmpdir(), 'aegis-claude') : '/tmp/aegis-claude';
}

/**
 * Rewrite MCP commands so they resolve inside the container. Absolute host
 * paths (both POSIX `/opt/homebrew/...` and Windows `C:\...\foo.exe`) do not
 * exist in the worker image; the same MCP servers are installed there on PATH.
 * Disabled or tool-restricted servers are skipped (Orca #41).
 */
export function containerizeMcpServers(mcpServers) {
  const out = {};
  for (const [name, cfg] of Object.entries(mcpServers || {})) {
    if (!cfg || typeof cfg !== 'object') continue;
    if (cfg.enabled === false || hasToolRestriction(cfg)) continue;
    const next = { ...cfg };
    if (typeof next.command === 'string') {
      next.command = normalizeContainerCommand(next.command);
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
 * Agno/Orca-style Lazy MCP Profile Pruning: avoids injecting 15k-30k tokens of
 * unused heavy MCP tool schemas (postgres, browser, graph) on quick/burst tasks.
 * Defaults to 'full' for 100% backward compatibility.
 *
 * @param {{mcpProfile?: string, profile?: string, contextKind?: string, compactContext?: boolean}} [opts]
 * @returns {'minimal'|'standard'|'full'}
 */
export function resolveMcpProfile(opts = {}) {
  const explicit = String(opts?.mcpProfile || '').trim().toLowerCase();
  if (explicit === 'minimal' || explicit === 'standard' || explicit === 'full') return explicit;
  const prof = String(opts?.profile || '').trim().toLowerCase();
  const kind = String(opts?.contextKind || '').trim().toLowerCase();
  if (opts?.compactContext === true || prof === 'readonly_fast' || kind === 'quick_fix') {
    return 'minimal';
  }
  return 'full';
}

const STANDARD_MCP_ALLOW = new Set(['aegis-gateway', 'gitnexus', 'codegraph']);

/**
 * Filter a merged mcpServers map according to the resolved Lazy MCP profile.
 */
export function pruneMcpServersByProfile(mcpServers, { profile = 'full', allowServers = [] } = {}) {
  const all = mcpServers && typeof mcpServers === 'object' ? mcpServers : {};
  if (profile === 'full') return { ...all };
  const extraAllow = new Set((Array.isArray(allowServers) ? allowServers : []).map((s) => String(s).toLowerCase()));
  const out = {};
  for (const [name, cfg] of Object.entries(all)) {
    const low = name.toLowerCase();
    if (extraAllow.has(low) || low === 'aegis-gateway' || low.startsWith('aegis')) {
      out[name] = cfg;
      continue;
    }
    if (profile === 'standard' && STANDARD_MCP_ALLOW.has(low)) {
      out[name] = cfg;
    }
  }
  return out;
}

/**
 * Merge host MCP servers (containerized) with the deployment-supplied
 * container-only ones, optionally pruned by Lazy MCP profile.
 * @param {object} hostMcpServers
 * @param {object} [extra] deployment-supplied servers
 * @param {{mcpProfile?: 'minimal'|'standard'|'full', allowMcpServers?: string[]}} [opts]
 * @returns the mcpServers map for the container.
 */
export function mergedMcpServers(hostMcpServers, extra = {}, opts = {}) {
  const merged = { ...containerizeMcpServers(hostMcpServers), ...containerizeMcpServers(extra) };
  return pruneMcpServersByProfile(merged, {
    profile: opts?.mcpProfile || 'full',
    allowServers: opts?.allowMcpServers,
  });
}

/**
 * Regenerate the staging files from the host config. Idempotent and safe to
 * call before every container spawn. Returns the mount spec used by
 * `buildAgentRunArgs`.
 *
 * @param {{env?: object, log?: Function, engine?: string, plan?: object,
 *          hookCliPath?: string, extraMcpServers?: object}} [opts]
 * @returns {{mount: string, mcpServers: string[], hooks: boolean, strategy: string, synced: boolean}}
 */
export function syncClaudeStaging(opts = {}) {
  const env = opts.env || process.env;
  const log = opts.log || (() => {});
  // The dispatch PLAN, not the raw table: an engine whose declared strategy is
  // not deployed must not get that strategy's settings either.
  const plan = opts.plan || planDispatch(opts.engine ?? 'claude');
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
  const workspaceReadOnly = Boolean(opts.workspaceReadOnly);
  const allowCodegraphRw = env.AEGIS_CODEGRAPH_RO_MOUNT === 'rw';
  const filterReadOnly = (src) => {
    if (!workspaceReadOnly || allowCodegraphRw || !src || typeof src !== 'object') return src || {};
    const out = {};
    for (const [k, v] of Object.entries(src)) {
      const cmd = String(v?.command ?? '').toLowerCase();
      if (k.toLowerCase() === 'codegraph' || cmd.endsWith('codegraph') || cmd.endsWith('codegraph.cmd')) {
        log('aegis-node: skipping codegraph MCP in :ro workspace (avoids EROFS on .codegraph/writer.pid; set AEGIS_CODEGRAPH_RO_MOUNT=rw to opt in)');
        continue;
      }
      out[k] = v;
    }
    return out;
  };

  const mcpOpts = {
    mcpProfile: opts?.mcpProfile || 'full',
    allowMcpServers: opts?.allowMcpServers,
  };

  // 1. .claude.json — copy host doc, then containerize its MCP command paths.
  let mcpSource = {};
  // Written even without a host file: Claude Code reads MCP servers only here.
  {
    const doc = existsSync(claudeJsonPath) ? JSON.parse(readFileSync(claudeJsonPath, 'utf8')) : {};
    mcpSource = doc.mcpServers || {};
    doc.mcpServers = filterReadOnly(mergedMcpServers(mcpSource, extra, mcpOpts));
    writeAtomicJson(join(stage, 'claude.json'), doc, { mode: 0o644 });
  }

  // 2. settings.json — host settings + the full container MCP catalog, so
  //    Claude Code finds servers either way it resolves them.
  //
  //    Written ALWAYS, even when the host has no settings.json. This file is
  //    bind-mounted at /home/agent/.claude/settings.json, and Docker creates a
  //    DIRECTORY when a mount source does not exist - Claude would then read a
  //    directory as its settings and every setting, including the hooks below,
  //    would be silently absent.
  const hostSettings = existsSync(settingsPath)
    ? JSON.parse(readFileSync(settingsPath, 'utf8'))
    : {};
  const hasOwnAttribution = 'attribution' in hostSettings || 'includeCoAuthoredBy' in hostSettings;
  const hasOwnPermissions = 'permissions' in hostSettings;
  const headlessDefaultAllow = [
    'Read', 'Grep', 'Glob', 'Edit', 'Write',
    'Bash(git *)', 'Bash(go *)', 'Bash(node *)', 'Bash(npm *)', 'Bash(pnpm *)',
    'Bash(bash scripts/self-verify.sh *)',
  ];
  const stagedMcp = filterReadOnly(mergedMcpServers(mcpSource, extra, mcpOpts));
  const keepPlugins = env.AEGIS_CLAUDE_KEEP_PLUGINS === '1' || env.AEGIS_CLAUDE_KEEP_PLUGINS === 'true';
  let staged = {
    // OpenBot-inspired headless defaults (never override explicit user settings).
    disableRemoteControl: true,
    switchModelsOnFlag: false,
    ...(hasOwnAttribution ? {} : { attribution: { commit: '', pr: '' } }),
    ...(hasOwnPermissions ? {} : { permissions: { allow: headlessDefaultAllow } }),
    ...hostSettings,
    // Isolate headless factory workers from personal interactive plugins/Stop-hooks
    // (e.g. security-guidance) that add minutes of latency per turn unless opted in.
    ...(keepPlugins ? {} : { enabledPlugins: {} }),
    mcpServers: stagedMcp,
  };
  if (stagedMcp.aegis?.headers?.Authorization === `Bearer \${${RUN_TOKEN_ENV}}`) {
    // Nobody can answer a permission prompt in a headless run, and the gateway
    // applies its own policy to every one of these calls.
    const allow = Array.isArray(staged.permissions?.allow) ? staged.permissions.allow : [];
    staged.permissions = { ...staged.permissions, allow: [...new Set([...allow, 'mcp__aegis'])] };
  }
  // The hook strategy is delivered through this file and nowhere else: without
  // the merge below, "strategy: hook" is a declaration the runtime ignores.
  const hooksStaged = plan.strategy === 'hook';
  if (hooksStaged) {
    staged = mergeClaudeHooks(staged, { cliPath: opts.hookCliPath });
  }
  writeAtomicJson(join(stage, 'settings.json'), staged, { mode: 0o644 });

  const mount = dockerMountList([
    `${home}:/home/agent/.claude:ro`,
    `${stage}/claude.json:/home/agent/.claude.json:ro`,
    `${stage}/settings.json:/home/agent/.claude/settings.json:ro`,
  ].join('|'), { platform: env.AEGIS_DOCKER_PLATFORM || process.platform });

  const npxWarnings = Object.entries(stagedMcp)
    .filter(([, cfg]) => isNpxCommand(cfg))
    .map(([name]) => name);
  if (npxWarnings.length > 0) {
    log(`aegis-node: WARNING claude MCP server(s) use npx under --read-only rootfs and may stall: ${npxWarnings.join(', ')}`);
  }
  const mcpServers = Object.keys(stagedMcp);
  log(`aegis-node: claude staging synced (${mcpServers.length} MCP servers: ${mcpServers.join(', ')}; strategy=${plan.strategy}${hooksStaged ? `, ${AEGIS_HOOK_EVENTS.length} hooks` : ''})`);
  return { mount, mcpServers, hooks: hooksStaged, strategy: plan.strategy, synced: true };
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
  const platform = opts.platform || env.AEGIS_DOCKER_PLATFORM || process.platform;
  const stage = stageDir(env);
  const home = hostClaudeHome(env);
  const problems = [];
  const checked = [];

  const need = (path, bit, what) => {
    try {
      const st = statSync(path);
      checked.push(path);
      // NTFS exposes no POSIX mode bits to Node, so checking 0o001/0o004
      // would always report false failures on Windows. drvfs maps host
      // permissions for uid 10001; R_OK is the host-side proxy.
      if (platform === 'win32') {
        accessSync(path, fsConstants.R_OK);
        return;
      }
      if ((st.mode & bit) === 0) {
        problems.push(`${what}: ${path} (mode ${(st.mode & 0o777).toString(8)})`);
      }
    } catch (err) {
      const hint = platform === 'win32' ? ` (run: ${windowsUserOnlyAclCommand(path)})` : '';
      problems.push(`${what}: ${path} — ${err.code ?? err.message}${hint}`);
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

/**
 * Marker that identifies a hook entry as OURS. Used only to replace our own
 * previous install on a re-sync; a user hook never matches it.
 */
export const AEGIS_HOOK_MARKER = 'hook_cli.mjs';

/**
 * The Claude Code lifecycle hooks AEGIS installs, and the hook_cli argv each
 * one runs. Two events today; the matrix claims `can_inject: true` for the
 * claude hook strategy, and UserPromptSubmit is what delivers it.
 */
export const AEGIS_HOOK_EVENTS = Object.freeze([
  { event: 'UserPromptSubmit', arg: 'user-prompt-submit' },
  { event: 'Stop', arg: 'stop' },
]);

/**
 * Where hook_cli.mjs lives INSIDE the worker container.
 *
 * The image build does `COPY node-daemon/ /app` (same reason agent-run.mjs is
 * /app/agent-run.mjs), so the interceptor is at /app/interceptors/. A host
 * absolute path here would be meaningless in the container and the hook would
 * silently never fire.
 */
export const CONTAINER_HOOK_CLI = '/app/interceptors/hook_cli.mjs';

/** True when a Claude hook group was installed by AEGIS. */
function isAegisHookGroup(group) {
  const entries = Array.isArray(group?.hooks) ? group.hooks : [];
  return entries.some((h) => typeof h?.command === 'string' && h.command.includes(AEGIS_HOOK_MARKER));
}

/**
 * Merge AEGIS's hooks into a Claude Code settings object.
 *
 * Two properties matter and both are tested:
 *   - a USER hook is never touched. Only groups that installed our own
 *     hook_cli are removed, so a hand-written PreToolUse hook survives.
 *   - re-running is IDEMPOTENT. Every dispatch re-syncs staging, so without
 *     this the settings file would grow one duplicate entry per run.
 *
 * @param {object} settings host settings.json contents (or {})
 * @param {{cliPath?: string}} [opts]
 * @returns {object} a new settings object; the input is not mutated
 */
export function mergeClaudeHooks(settings, opts = {}) {
  const cli = opts.cliPath || CONTAINER_HOOK_CLI;
  const out = { ...(settings || {}) };
  const hooks = { ...(out.hooks || {}) };
  for (const { event, arg } of AEGIS_HOOK_EVENTS) {
    const existing = Array.isArray(hooks[event]) ? hooks[event] : [];
    const kept = existing.filter((group) => !isAegisHookGroup(group));
    hooks[event] = [...kept, { hooks: [{ type: 'command', command: `node ${cli} ${arg}` }] }];
  }
  out.hooks = hooks;
  return out;
}

/** True when the settings already carry our hooks (used by the healthcheck). */
export function hasAegisHooks(settings) {
  const hooks = settings?.hooks || {};
  return AEGIS_HOOK_EVENTS.every(({ event }) =>
    (Array.isArray(hooks[event]) ? hooks[event] : []).some(isAegisHookGroup));
}

