// node-daemon/workspace_sandbox_guard.mjs — F17-Δ13 #193:
// Ensure host-mode reads/writes stay strictly inside the workspace root.
import { resolve, sep } from 'node:path';

export function isPathInsideWorkspace(workspaceRoot, candidatePath) {
  const root = resolve(workspaceRoot);
  const target = resolve(root, candidatePath);
  return target === root || target.startsWith(root + sep);
}
