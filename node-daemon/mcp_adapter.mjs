// node-daemon/mcp_adapter.mjs — Shared MCP normalization, ACP wire formatting,
// Windows/POSIX container command rewriting, and Codex TOML rendering.
// Pure, zero external dependencies.

// Changed-tool schema quarantine and subagent MCP inheritance, kept in their own module
// and re-exported here so callers have one MCP entry point.
export {
  ERR_MCP_TOOL_QUARANTINED,
  hashMcpToolSpec,
  evaluateMcpToolQuarantine,
  filterQuarantinedTools,
  filterSubagentMcpTools,
} from './mcp_quarantine.mjs';

const WIN_ABS_PATH_RE = /^[A-Za-z]:[\\/]/;
const WIN_EXT_RE = /\.(exe|cmd|bat)$/i;
const TOML_BARE_KEY_RE = /^[A-Za-z0-9_-]+$/;

/**
 * Rewrite an MCP command path so it resolves on PATH inside the Linux worker
 * container. Handles both POSIX absolute paths (`/opt/homebrew/bin/gitnexus`
 * -> `gitnexus`) and Windows absolute paths (`C:\Tools\gitnexus.exe` -> `gitnexus`,
 * `C:\npm\mcp.cmd` -> `mcp`).
 * @param {string} cmd
 * @returns {string}
 */
export function normalizeContainerCommand(cmd) {
  if (typeof cmd !== 'string') return cmd;
  const trimmed = cmd.trim();
  if (!trimmed) return trimmed;
  if (trimmed.startsWith('/')) {
    return trimmed.split('/').pop() || trimmed;
  }
  if (WIN_ABS_PATH_RE.test(trimmed)) {
    const base = trimmed.split(/[\\/]/).pop() || trimmed;
    return base.replace(WIN_EXT_RE, '') || base;
  }
  return trimmed;
}

/**
 * True when an MCP entry launches via `npx` / `npx.cmd`, which stalls under
 * `--read-only` container rootfs when trying to fetch from npm registry.
 * @param {object} cfg
 * @returns {boolean}
 */
export function isNpxCommand(cfg) {
  if (!cfg || typeof cfg !== 'object') return false;
  const cmd = normalizeContainerCommand(String(cfg.command ?? '')).toLowerCase();
  return cmd === 'npx';
}

/**
 * Fail-closed guard (Orca #41): refuse forwarding an MCP server that carries
 * tool allowlist/denylist restrictions when the target transport cannot enforce
 * them natively.
 * @param {object} cfg
 * @returns {boolean}
 */
export function hasToolRestriction(cfg) {
  if (!cfg || typeof cfg !== 'object') return false;
  for (const key of ['tool_allowlist', 'tool_denylist', 'toolAllowlist', 'toolDenylist']) {
    if (Array.isArray(cfg[key]) && cfg[key].length > 0) return true;
  }
  return false;
}

/**
 * Convert a string-keyed env/headers map to ACP's `[{ name, value }]` array.
 * @param {Record<string, unknown>|undefined|null} obj
 * @returns {Array<{name: string, value: string}>}
 */
function toNameValueList(obj) {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return [];
  const out = [];
  for (const [k, v] of Object.entries(obj)) {
    const name = String(k ?? '').trim();
    if (!name || v === undefined || v === null) continue;
    out.push({ name, value: String(v) });
  }
  return out;
}

/**
 * Convert `d.context.mcp_servers` (Gateway SSOT map or Factory normalized map)
 * into the ACP `session/new` / `session/load` `mcpServers` array format.
 * Disabled or tool-restricted entries are dropped (Orca #41).
 * @param {Record<string, object>|Array<object>|undefined|null} mcpServers
 * @returns {Array<object>}
 */
export function formatAcpMcpServers(mcpServers) {
  if (!mcpServers) return [];
  if (Array.isArray(mcpServers)) return mcpServers.filter((s) => s && typeof s === 'object' && !hasToolRestriction(s) && s.enabled !== false);
  if (typeof mcpServers !== 'object') return [];
  const out = [];
  for (const [key, cfg] of Object.entries(mcpServers)) {
    if (!cfg || typeof cfg !== 'object') continue;
    if (cfg.enabled === false || hasToolRestriction(cfg)) continue;
    const name = String(cfg.name || key || '').trim();
    if (!name) continue;
    const url = typeof cfg.url === 'string' ? cfg.url.trim() : '';
    const cmd = typeof cfg.command === 'string' ? cfg.command.trim() : '';
    const transport = String(cfg.transport || (url && !cmd ? 'http' : 'stdio')).toLowerCase().trim();
    if ((transport === 'http' || transport === 'sse') && url) {
      out.push({
        type: transport,
        name,
        url,
        headers: toNameValueList(cfg.headers),
      });
    } else if (cmd) {
      out.push({
        name,
        command: cmd,
        args: Array.isArray(cfg.args) ? cfg.args.map(String) : [],
        env: toNameValueList(cfg.env),
      });
    }
  }
  return out;
}

/** Environment variable that carries the run token into the agent process. */
export const RUN_TOKEN_ENV = 'AEGIS_RUN_TOKEN';

/**
 * The gateway's own MCP server for one run, keyed by name, or null when the
 * dispatch carries none. Staged config files are shared by every run on the
 * node, so they name the variable; only ACP, which gets its servers per
 * session, is handed the token itself (`inline`).
 * @param {{mcp_url?: string, run_token?: string}} d dispatch payload
 * @param {{inline?: boolean}} [opts]
 * @returns {Record<string, object>|null}
 */
export function gatewayMcpServer(d, { inline = false } = {}) {
  const url = String(d?.mcp_url ?? '').trim();
  const token = String(d?.run_token ?? '').trim();
  if (!url || !token) return null;
  return {
    aegis: {
      type: 'http',
      url,
      headers: { Authorization: `Bearer ${inline ? token : '${' + RUN_TOKEN_ENV + '}'}` },
      // Longer than the gateway holds an aegis_await call.
      timeout: 300_000,
    },
  };
}

function tomlKey(key) {
  const k = String(key ?? '').trim();
  if (TOML_BARE_KEY_RE.test(k)) return k;
  return JSON.stringify(k);
}

function tomlString(val) {
  return JSON.stringify(String(val ?? ''));
}

/**
 * Render an MCP servers map into Codex `config.toml` `[mcp_servers.<name>]`
 * sections. Drops disabled and tool-restricted entries.
 * @param {Record<string, object>|undefined|null} mcpServers
 * @returns {string}
 */
export function renderCodexMcpToml(mcpServers) {
  if (!mcpServers || typeof mcpServers !== 'object') return '';
  const names = Object.keys(mcpServers).sort();
  const blocks = [];
  for (const key of names) {
    const cfg = mcpServers[key];
    if (!cfg || typeof cfg !== 'object') continue;
    if (cfg.enabled === false || hasToolRestriction(cfg)) continue;
    const name = String(cfg.name || key || '').trim();
    if (!name) continue;
    const url = typeof cfg.url === 'string' ? cfg.url.trim() : '';
    const cmd = typeof cfg.command === 'string' ? normalizeContainerCommand(cfg.command) : '';
    const section = `[mcp_servers.${tomlKey(name)}]`;
    const lines = [section];
    if (url && !cmd) {
      lines.push(`url = ${tomlString(url)}`);
      let hdrs = cfg.headers && typeof cfg.headers === 'object' ? Object.entries(cfg.headers) : [];
      if (cfg.headers?.Authorization === `Bearer \${${RUN_TOKEN_ENV}}`) {
        // Codex does not expand variables in headers. The gateway applies its
        // own policy to these tools, and codex exec has nobody to ask.
        lines.push(`bearer_token_env_var = ${tomlString(RUN_TOKEN_ENV)}`);
        lines.push(`tool_timeout_sec = ${Math.round(cfg.timeout / 1000)}`);
        lines.push('default_tools_approval_mode = "approve"');
        hdrs = hdrs.filter(([k]) => k !== 'Authorization');
      }
      if (hdrs.length > 0) {
        lines.push('');
        lines.push(`[mcp_servers.${tomlKey(name)}.http_headers]`);
        for (const [hk, hv] of hdrs) {
          if (hv !== undefined && hv !== null) lines.push(`${tomlKey(hk)} = ${tomlString(hv)}`);
        }
      }
    } else if (cmd) {
      lines.push(`command = ${tomlString(cmd)}`);
      if (Array.isArray(cfg.args) && cfg.args.length > 0) {
        lines.push(`args = [${cfg.args.map((a) => tomlString(a)).join(', ')}]`);
      }
      const envs = cfg.env && typeof cfg.env === 'object' ? Object.entries(cfg.env) : [];
      if (envs.length > 0) {
        lines.push('');
        lines.push(`[mcp_servers.${tomlKey(name)}.env]`);
        for (const [ek, ev] of envs) {
          if (ev !== undefined && ev !== null) lines.push(`${tomlKey(ek)} = ${tomlString(ev)}`);
        }
      }
    } else {
      continue;
    }
    blocks.push(lines.join('\n'));
  }
  return blocks.join('\n\n');
}
