// node-daemon/windows_path_merge.mjs — F17-Δ8 #90:
// Case-preserving PATH deduplication & merge for Windows/WSL/POSIX.
// M2.3 (911-689): fail-closed argument guard for .cmd/.bat spawns (CVE-2024-24576).
// cmd.exe re-parses every argument, so an argument carrying a shell
// metacharacter can inject a second command. Escaping is not reliable here,
// so unsafe arguments are rejected instead of rewritten.

const WINDOWS_BATCH_UNSAFE = /[&|<>^%!\r\n\u0000]/;

/** True for .cmd/.bat executables, which run through cmd.exe argument parsing. */
export function isWindowsBatchExecutable(file) {
  return typeof file === 'string' && /\.(cmd|bat)$/i.test(file);
}

/**
 * Returns the argument unchanged when it is safe to pass to a .cmd/.bat
 * executable; throws otherwise (non-strings included). Fail-closed.
 */
export function sanitizeWindowsBatchArg(arg) {
  if (typeof arg !== 'string' || WINDOWS_BATCH_UNSAFE.test(arg)) {
    throw new Error(`unsafe windows batch argument: ${JSON.stringify(arg)}`);
  }
  return arg;
}

/**
 * Validates a whole argv. Returns { ok: true, args } or
 * { ok: false, index, reason } for the first unsafe argument.
 */
export function validateWindowsBatchArgs(args) {
  if (!Array.isArray(args)) {
    return { ok: false, index: -1, reason: 'unsafe windows batch argument: argv is not an array' };
  }
  const out = [];
  for (let i = 0; i < args.length; i += 1) {
    try {
      out.push(sanitizeWindowsBatchArg(args[i]));
    } catch (err) {
      return { ok: false, index: i, reason: err.message };
    }
  }
  return { ok: true, args: out };
}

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
