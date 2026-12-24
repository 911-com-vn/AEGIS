// node-daemon/archive_hook_env.mjs — F17-Δ10 #89:
// Build safe minimal environment for worktree archive cleanup hooks.

export function buildArchiveHookEnv({ workspaceId, worktreePath, repoDir }) {
  return {
    AEGIS_WORKSPACE_ID: String(workspaceId ?? ''),
    AEGIS_WORKTREE_PATH: String(worktreePath ?? ''),
    AEGIS_REPO_DIR: String(repoDir ?? ''),
    AEGIS_HOOK_PHASE: 'archive',
  };
}
