// node-daemon/disk_analysis.mjs — F17-Δ8 #82:
// Directory disk-usage analyzer for safe worktree/temp cleanup.

import { readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';

export function measureDirBytes(dirPath, maxDepth = 4) {
  let total = 0;
  function walk(cur, depth) {
    if (depth < 0) return;
    let entries;
    try { entries = readdirSync(cur, { withFileTypes: true }); } catch { return; }
    for (const e of entries) {
      const full = join(cur, e.name);
      try {
        if (e.isDirectory()) walk(full, depth - 1);
        else if (e.isFile()) total += statSync(full).size;
      } catch { /* skip unreadable */ }
    }
  }
  walk(dirPath, maxDepth);
  return total;
}

export function analyzeWorkspaceDisk(rootDir) {
  let entries = [];
  try { entries = readdirSync(rootDir, { withFileTypes: true }); } catch { return []; }
  const out = [];
  for (const e of entries) {
    if (!e.isDirectory()) continue;
    const path = join(rootDir, e.name);
    out.push({ name: e.name, path, bytes: measureDirBytes(path) });
  }
  return out.sort((a, b) => b.bytes - a.bytes);
}
