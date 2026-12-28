// node-daemon/github_identity_broker.mjs — Per-person managed GitHub identity
// broker helpers for token-free git/gh launchers (Paperclip Wave 6 #1).
//
// Rules:
//   - Local-only git subcommands never call the broker.
//   - `gh repo create`, `gh repo new`, and `gh repo fork` are blocked in favor
//     of audited MCP tools (`create_repository` / `fork_repository`).
//   - Low-trust executions (`trustTier === 'low'`) NEVER receive raw GitHub
//     credentials, even if a sponsor has a connected account.

const LOCAL_ONLY_GIT_SUBCOMMANDS = new Set([
  'status',
  'diff',
  'diff-files',
  'diff-index',
  'write-tree',
  'log',
  'rev-parse',
  'add',
  'config',
  'branch',
  'checkout',
  'switch',
  'reset',
  'restore',
  'stash',
]);

/**
 * Inspect git argv past global options (-C, -c, --git-dir, --work-tree) and
 * report whether the command never requires a network GitHub credential.
 */
export function isLocalOnlyGitCommand(args = []) {
  let i = 0;
  while (i < args.length) {
    const a = String(args[i] ?? '');
    if (a === '-C' || a === '-c' || a === '--git-dir' || a === '--work-tree') {
      i += 2;
      continue;
    }
    if (a.startsWith('-')) {
      i += 1;
      continue;
    }
    return LOCAL_ONLY_GIT_SUBCOMMANDS.has(a);
  }
  return false;
}

/**
 * Block destructive/provisioning `gh repo create|new|fork` commands when running
 * under a managed broker so repository creation flows through audited MCP tools.
 */
export function isBlockedManagedGhCommand(args = []) {
  const cleaned = args.map((a) => String(a ?? '').trim()).filter(Boolean);
  if (cleaned.includes('--help') || cleaned.includes('-h')) {
    return { blocked: false, reason: '' };
  }
  if (cleaned[0] === 'repo' && (cleaned[1] === 'create' || cleaned[1] === 'new' || cleaned[1] === 'fork')) {
    const tool = cleaned[1] === 'fork' ? 'fork_repository' : 'create_repository';
    return {
      blocked: true,
      reason: `Managed gh blocks "gh repo ${cleaned[1]}"; use the audited MCP tool "${tool}" instead.`,
    };
  }
  return { blocked: false, reason: '' };
}

/**
 * Resolve one ephemeral GitHub credential for a single managed git/gh invocation.
 * Never persists credentials to disk; denies low-trust executions unconditionally.
 */
export async function resolveManagedGitHubCredential({
  trustTier = 'standard',
  activeIdentityContextId = '',
  fetchCredential,
} = {}) {
  if (String(trustTier).toLowerCase() === 'low') {
    return { ok: false, reason: 'low_trust_credential_denied' };
  }
  if (!activeIdentityContextId) {
    return { ok: false, reason: 'missing_identity_context' };
  }
  if (typeof fetchCredential !== 'function') {
    return { ok: false, reason: 'broker_unconfigured' };
  }
  const res = await fetchCredential(activeIdentityContextId);
  if (!res || !res.token) {
    return { ok: false, reason: res?.reason || 'no_eligible_credential' };
  }
  return {
    ok: true,
    token: String(res.token),
    authorName: String(res.authorName || 'AEGIS'),
    authorEmail: String(res.authorEmail || 'noreply@aegis.local'),
  };
}
