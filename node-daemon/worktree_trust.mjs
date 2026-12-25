// node-daemon/worktree_trust.mjs — F17-Δ7 #48:
// Trust gate required before executing repository setup scripts inside a newly
// created worktree (adapted from Orca `created-worktree-setup-trust.ts`).

import { resolve } from 'node:path';

function normalizeRepoKey(repoFingerprint) {
  const resolved = resolve(String(repoFingerprint ?? '')).replace(/[\\/]+$/, '') || resolve(String(repoFingerprint ?? ''));
  return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

export function createWorktreeTrustStore(initialTrusted = []) {
  const trusted = new Set(initialTrusted.map((p) => normalizeRepoKey(p)));
  return {
    trust(repoFingerprint) {
      trusted.add(normalizeRepoKey(repoFingerprint));
    },
    revoke(repoFingerprint) {
      trusted.delete(normalizeRepoKey(repoFingerprint));
    },
    canRunSetupHooks(repoFingerprint) {
      return trusted.has(normalizeRepoKey(repoFingerprint));
    },
  };
}
