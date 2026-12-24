// node-daemon/system_wave_j.mjs — F17-Δ20 Wave J helpers:
// #260 memoizeSuccessful, #279 lsof nonblocking args, #280 timeline lane order,
// #283 proxy pool key, #290 compile cache hint.

export function memoizeSuccessful(fn) {
  let cached;
  let hasValue = false;
  return async (...args) => {
    if (hasValue) return cached;
    const result = await fn(...args);
    cached = result;
    hasValue = true;
    return result;
  };
}

export const LSOF_NONBLOCKING_ARGS = Object.freeze(['-n', '-P', '-b']);

export function timelineLanePriority(kind) {
  if (kind === 'control' || kind === 'cancel' || kind === 'approval') return 0;
  if (kind === 'status' || kind === 'heartbeat') return 1;
  return 2;
}

export function proxyPoolKey(proxyUrl) {
  try {
    const u = new URL(proxyUrl);
    return `${u.protocol}//${u.hostname}:${u.port || (u.protocol === 'https:' ? '443' : '80')}`;
  } catch {
    return 'direct';
  }
}

export function shouldEnableCompileCache(nodeVersion = process.versions.node) {
  const major = Number(String(nodeVersion).split('.')[0]);
  return Number.isFinite(major) && major >= 22;
}
