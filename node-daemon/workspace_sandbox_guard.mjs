// node-daemon/workspace_sandbox_guard.mjs — F17-Δ13 #193:
// Ensure host-mode reads/writes stay strictly inside the workspace root.
import { isAbsolute, relative, resolve, sep } from 'node:path';

export function isPathInsideWorkspace(workspaceRoot, candidatePath) {
  const norm = (p) => (process.platform === 'win32' ? p.toLowerCase() : p);
  const root = norm(resolve(workspaceRoot));
  const target = norm(resolve(root, candidatePath));
  const rel = relative(root, target);
  return rel === '' || (rel !== '..' && !rel.startsWith('..' + sep) && !isAbsolute(rel));
}
