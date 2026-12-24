// node-daemon/owned_runtime_cleanup.mjs — F17-Δ8 #84:
// Ensure failed-start ephemeral containers/temps are always torn down.

export function createOwnedResourceTracker() {
  const cleanups = [];
  return {
    register(name, fn) {
      cleanups.push({ name, fn });
    },
    async cleanupAll() {
      const errors = [];
      for (let i = cleanups.length - 1; i >= 0; i -= 1) {
        try { await cleanups[i].fn(); } catch (err) {
          errors.push({ name: cleanups[i].name, error: err?.message ?? String(err) });
        }
      }
      cleanups.length = 0;
      return { ok: errors.length === 0, errors };
    },
  };
}
