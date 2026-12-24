// node-daemon/worktree_trust.mjs — F17-Δ7 #48:
// Trust gate required before executing repository setup scripts inside a newly
// created worktree (adapted from Orca `created-worktree-setup-trust.ts`).

export function createWorktreeTrustStore(initialTrusted = []) {
  const trusted = new Set(initialTrusted.map((p) => String(p).toLowerCase()));
  return {
    trust(repoFingerprint) {
      trusted.add(String(repoFingerprint).toLowerCase());
    },
    revoke(repoFingerprint) {
      trusted.delete(String(repoFingerprint).toLowerCase());
    },
    canRunSetupHooks(repoFingerprint) {
      return trusted.has(String(repoFingerprint).toLowerCase());
    },
  };
}
