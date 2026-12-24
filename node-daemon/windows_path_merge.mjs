// node-daemon/windows_path_merge.mjs — F17-Δ8 #90:
// Case-preserving PATH deduplication & merge for Windows/WSL/POSIX.

export function mergePathSegments(basePath, extraDirs = [], { platform = process.platform } = {}) {
  const sep = platform === 'win32' ? ';' : ':';
  const norm = (s) => (platform === 'win32' ? s.toLowerCase().replace(/[\\/]+$/, '') : s.replace(/\/+$/, ''));
  const seen = new Set();
  const out = [];
  for (const part of [...extraDirs, ...String(basePath ?? '').split(sep)]) {
    const clean = String(part ?? '').trim();
    if (!clean) continue;
    const key = norm(clean);
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(clean);
  }
  return out.join(sep);
}
