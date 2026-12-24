// node-daemon/system_guards_wave_d.mjs — F17-Δ14 #174, #177, #182, #184, #189.

const BLOCKED_SHORTCUTS = new Set(['ctrl+w', 'cmd+w', 'ctrl+shift+delete', 'alt+f4']);

// #174: Browser press guard blocking destructive keyboard shortcuts.
export function isBlockedBrowserShortcut(combo) {
  return BLOCKED_SHORTCUTS.has(String(combo ?? '').trim().toLowerCase());
}

// #177: Recorder permission gate.
export function canRecordSession({ granted = false, explicitScope = '' } = {}) {
  return Boolean(granted && explicitScope);
}

// #182: SSH host key pinning check.
export function verifySshHostKey(knownHosts, host, fingerprint) {
  const expected = knownHosts?.[host];
  if (!expected) return { ok: false, reason: 'unknown_host' };
  return expected === fingerprint ? { ok: true } : { ok: false, reason: 'fingerprint_mismatch' };
}

// #184: Windows one-hop updater plan (stage new binary beside locked exe).
export function planWindowsOneHopUpdate(currentExePath, newVersion) {
  return {
    currentExePath,
    stagedExePath: `${currentExePath}.${newVersion}.new`,
    backupExePath: `${currentExePath}.bak`,
  };
}

// #189: Rolling host update batch planner.
export function planRollingUpdateBatches(nodeIds, batchSize = 2) {
  const size = Math.max(1, batchSize);
  const batches = [];
  for (let i = 0; i < nodeIds.length; i += size) {
    batches.push(nodeIds.slice(i, i + size));
  }
  return batches;
}
