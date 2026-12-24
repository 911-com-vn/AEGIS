// node-daemon/arch_p1_wave_m.mjs — F17-Δ23 Wave M Arch P1 helpers:
// #302 early safety, #304 policy sync, #305 runtime prune, #307 health probe,
// #327 served profile, #333 error chain, #334 acquisition dedupe, #335 bootstrap status,
// #336 exec path lookup, #343 conpty fallback, #345 admin status, #346 crashpad pipe,
// #352 listener budget, #360 host not served, #368 turn probe, #385 relay link,
// #395 session file resolver, #396 subagent id bounds.

export function checkEarlySafety({ nodeMajor, minMajor = 20 }) {
  return { ok: nodeMajor >= minMajor, reason: nodeMajor >= minMajor ? 'ok' : `node>=${minMajor} required` };
}

export function mergeLivePolicyFlags(current, patch) {
  return { ...current, ...patch };
}

export function selectPrunableVersions(installed, activeSet, keepLatest = 2) {
  const candidates = installed.filter((v) => !activeSet.has(v));
  return candidates.length <= keepLatest ? [] : candidates.slice(0, candidates.length - keepLatest);
}

export function formatErrorChain(err, maxDepth = 4) {
  const parts = [];
  let cur = err;
  for (let i = 0; i < maxDepth && cur; i += 1) {
    parts.push(cur.message ?? String(cur));
    cur = cur.cause;
  }
  return parts.join(' <- ');
}

export function sanitizeSubagentId(raw, maxLen = 64) {
  const clean = String(raw ?? '').replace(/[^A-Za-z0-9_.-]/g, '_');
  return clean.slice(0, maxLen) || 'sub_default';
}

export function checkListenerBudget(count, budget = 50) {
  return { ok: count <= budget, count, budget };
}

export function classifyHostNotServedError(msg) {
  const s = String(msg ?? '').toLowerCase();
  if (s.includes('daemon not running') || s.includes('not served')) return 'host_reachable_daemon_down';
  return 'network_unreachable';
}

export function isBootstrapReady(stage) {
  return stage === 'ready';
}

export function resolveServedProfileDir(baseDir, profileId) {
  const safe = String(profileId ?? 'default').replace(/[^A-Za-z0-9_-]/g, '_');
  return `${baseDir}/${safe}`;
}

export function resolveSessionCandidates(homeDir, engine) {
  if (engine === 'claude') return [`${homeDir}/.claude/projects`, `${homeDir}/.claude.json`];
  if (engine === 'codex') return [`${homeDir}/.codex/sessions`, `${homeDir}/.codex/auth.json`];
  return [`${homeDir}/.config/${engine}`];
}
