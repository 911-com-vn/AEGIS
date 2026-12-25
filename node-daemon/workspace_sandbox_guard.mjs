// node-daemon/workspace_sandbox_guard.mjs — F17-Δ13 #193:
// Ensure host-mode reads/writes stay strictly inside the workspace root.
import { posix, win32 } from 'node:path';

export function isPathInsideWorkspace(workspaceRoot, candidatePath) {
  // A drive-letter root carries Windows semantics (backslash separators, case
  // folding) even when the check runs on another platform.
  const windows = process.platform === 'win32' || /^[a-zA-Z]:[\\/]/.test(workspaceRoot);
  const path = windows ? win32 : posix;
  const norm = (p) => (windows ? p.toLowerCase() : p);
  const root = norm(path.resolve(workspaceRoot));
  const target = norm(path.resolve(root, candidatePath));
  const rel = path.relative(root, target);
  return rel === '' || (rel !== '..' && !rel.startsWith('..' + path.sep) && !path.isAbsolute(rel));
}
