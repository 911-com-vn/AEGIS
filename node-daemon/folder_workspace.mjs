// node-daemon/folder_workspace.mjs — F17-Δ8 #83:
// First-class non-git folder workspace support (never assume git worktree).

import { existsSync } from 'node:fs';
import { join, resolve } from 'node:path';

export function inspectWorkspaceKind(dirPath) {
  const abs = resolve(dirPath);
  const hasGit = existsSync(join(abs, '.git'));
  return {
    path: abs,
    kind: hasGit ? 'git' : 'folder',
    supportsWorktrees: hasGit,
  };
}
