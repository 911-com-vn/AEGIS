// node-daemon/mcp_quarantine.mjs - changed-tool schema quarantine and 4-mode fail-closed
// subagent MCP inheritance. Pure; node:crypto is the only dependency.
//   1. hashMcpToolSpec: canonical SHA-256 over { name, description, inputSchema }, so a
//      1-character rug-pull in a description or schema changes the digest.
//   2. Quarantine: a tool whose digest differs from its approved digest stays blocked with
//      ERR_MCP_TOOL_QUARANTINED until it is explicitly re-approved. No approved digest
//      means no approval, so the tool is blocked too (fail closed).
//   3. Subagent inheritance: on | read-only | ask-changes | need-approval (default
//      need-approval). A runtime without an onPermission callback cannot enforce
//      ask-changes / need-approval, so those degrade to read-only, as does an unknown
//      mode. A tool is read-only only when positively identified as such: an explicit
//      read-only annotation, or a read verb as its first name token, and in both cases
//      no mutating token anywhere in the name.

import { createHash } from 'node:crypto';

/** Error code carried by every quarantined tool. */
export const ERR_MCP_TOOL_QUARANTINED = 'ERR_MCP_TOOL_QUARANTINED';

/** The four subagent MCP inheritance modes. */
export const SUBAGENT_MCP_MODES = Object.freeze(['on', 'read-only', 'ask-changes', 'need-approval']);

const DEFAULT_MODE = 'need-approval';
const READ_VERBS = new Set([
  'read', 'get', 'list', 'search', 'fetch', 'query', 'find', 'show', 'describe', 'inspect', 'view', 'stat',
  'status', 'diff', 'log', 'check', 'lookup', 'resolve', 'count', 'head', 'tail', 'grep', 'browse', 'ping',
  'whoami', 'exists', 'validate', 'preview', 'scan', 'summarize', 'explain', 'help',
]);
const WRITE_TOKENS = new Set([
  'write', 'create', 'update', 'delete', 'remove', 'put', 'post', 'patch', 'set', 'exec', 'execute', 'run',
  'send', 'push', 'commit', 'merge', 'move', 'copy', 'rename', 'upload', 'download', 'install', 'apply',
  'modify', 'edit', 'replace', 'insert', 'drop', 'truncate', 'invoke', 'call', 'emit', 'publish', 'trigger',
  'approve', 'reject', 'grant', 'revoke', 'restart', 'kill', 'stop', 'start', 'save', 'add', 'new', 'make',
  'build', 'deploy', 'release', 'rollback', 'reset', 'clear', 'sync', 'import', 'export', 'eval', 'spawn',
  'shell', 'bash', 'terminal',
]);

// JSON.stringify drops these in objects and turns them into null in arrays.
const dropped = (v) => v === undefined || typeof v === 'function' || typeof v === 'symbol';

/** JSON with object keys sorted recursively; array order is data and is kept. */
function canonicalJson(value) {
  if (value === null || typeof value !== 'object') return JSON.stringify(value) ?? 'null';
  if (Array.isArray(value)) return `[${value.map(canonicalJson).join(',')}]`;
  const keys = Object.keys(value).filter((k) => !dropped(value[k])).sort();
  return `{${keys.map((k) => `${JSON.stringify(k)}:${canonicalJson(value[k])}`).join(',')}}`;
}

/** Canonical SHA-256 (hex) of an MCP tool spec. */
export function hashMcpToolSpec(tool) {
  const spec = tool && typeof tool === 'object' ? tool : {};
  const canonical = canonicalJson({ name: spec.name, description: spec.description, inputSchema: spec.inputSchema });
  return createHash('sha256').update(canonical).digest('hex');
}

/** Compare a tool with its approved digest; anything but an exact match is quarantined. */
export function evaluateMcpToolQuarantine(tool, approvedDigest) {
  const name = tool && typeof tool.name === 'string' ? tool.name : '';
  const digest = hashMcpToolSpec(tool);
  const approved = typeof approvedDigest === 'string' ? approvedDigest.trim().toLowerCase() : '';
  const reason = !approved ? 'tool has no approved digest'
    : digest !== approved ? 'tool spec digest differs from the approved digest' : '';
  return {
    ok: !reason,
    quarantined: Boolean(reason),
    code: reason ? ERR_MCP_TOOL_QUARANTINED : '',
    name,
    digest,
    approvedDigest: approved,
    reason,
  };
}

function approvedDigestFor(approvedMap, name) {
  if (approvedMap instanceof Map) return approvedMap.get(name);
  if (approvedMap && typeof approvedMap === 'object' && Object.hasOwn(approvedMap, name)) return approvedMap[name];
  return undefined;
}

/** Split tools into the approved ones and the quarantined ones (each entry carries the verdict and `tool`). */
export function filterQuarantinedTools(tools, approvedMap) {
  const allowed = [];
  const quarantined = [];
  for (const tool of Array.isArray(tools) ? tools : []) {
    const name = tool && typeof tool.name === 'string' ? tool.name : '';
    const verdict = evaluateMcpToolQuarantine(tool, approvedDigestFor(approvedMap, name));
    if (verdict.quarantined) quarantined.push({ ...verdict, tool });
    else allowed.push(tool);
  }
  return { allowed, quarantined };
}

function nameTokens(name) {
  return String(name ?? '')
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .toLowerCase()
    .split(/[^a-z0-9]+/)
    .filter(Boolean);
}

/** @returns {boolean|null} true/false when the spec says so explicitly, null when it does not. */
function explicitReadOnly(tool) {
  const a = tool.annotations && typeof tool.annotations === 'object' ? tool.annotations : {};
  if (a.destructiveHint === true || a.readOnlyHint === false) return false;
  const risk = String(tool.riskLevel ?? tool.risk_level ?? '').trim().toLowerCase();
  if (risk === 'write' || risk === 'destructive') return false;
  if (a.readOnlyHint === true || tool.readOnly === true || tool.read_only === true || risk === 'read') return true;
  return null;
}

/** True only for a tool positively identified as read-only; a mutating name token wins over an annotation. */
export function isReadOnlyMcpTool(tool) {
  if (!tool || typeof tool !== 'object') return false;
  const tokens = nameTokens(tool.name);
  if (!tokens.length || tokens.some((t) => WRITE_TOKENS.has(t))) return false;
  const explicit = explicitReadOnly(tool);
  if (explicit === false) return false;
  return explicit === true || READ_VERBS.has(tokens[0]);
}

/**
 * Resolve a requested inheritance mode to the one that can actually be enforced. Only an
 * absent mode takes the default; any other value outside the four modes is unknown.
 */
export function resolveSubagentMcpMode(mode, supportsOnPermission) {
  const requested = typeof mode === 'string' ? mode.trim().toLowerCase() : '';
  const name = mode === undefined ? DEFAULT_MODE : requested;
  const canAsk = supportsOnPermission === true;
  if (name === 'on' || ((name === 'ask-changes' || name === 'need-approval') && canAsk)) {
    return { mode: name, effectiveMode: name, failClosed: false };
  }
  return { mode: name, effectiveMode: 'read-only', failClosed: name !== 'read-only' };
}

/**
 * The MCP tools a subagent inherits. `on` inherits everything, and so do `ask-changes` /
 * `need-approval` when the runtime gates them through its permission callback; read-only
 * strips every tool that is not positively read-only, and is what a fail-closed mode becomes.
 */
export function filterSubagentMcpTools(tools, opts) {
  const { mode, supportsOnPermission } = opts && typeof opts === 'object' ? opts : {};
  const list = Array.isArray(tools) ? tools.filter((t) => t && typeof t === 'object') : [];
  const resolved = resolveSubagentMcpMode(mode, supportsOnPermission);
  if (resolved.effectiveMode !== 'read-only') return { ...resolved, tools: list, stripped: [] };
  const readOnly = list.filter(isReadOnlyMcpTool);
  return { ...resolved, tools: readOnly, stripped: list.filter((t) => !isReadOnlyMcpTool(t)) };
}
