// node-daemon/legacy_wsl_auth_drain.mjs — F17-Δ9 #19:
// Plan cleanup of legacy WSL credential files when moving to a managed home.

export function planLegacyWslAuthDrain({ legacyPaths = [], managedHomeExists = false }) {
  if (!managedHomeExists) return { safe: false, remove: [], reason: 'managed_home_missing' };
  const remove = legacyPaths.filter((p) => typeof p === 'string' && p.includes('auth'));
  return { safe: true, remove, reason: remove.length > 0 ? 'drain_ready' : 'nothing_to_drain' };
}
