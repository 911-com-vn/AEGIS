// node-daemon/sandbox_provider.mjs — Standardized Cloud Sandbox Provider
// interface & registry (Paperclip Wave 10 #18).

export const BUILTIN_SANDBOX_PROVIDERS = Object.freeze({
  'docker-local': {
    id: 'docker-local',
    remote: false,
    supportsDuplexBridge: true,
    supportsReadonlyRootfs: true,
    supportsFileSync: true,
  },
  e2b: {
    id: 'e2b',
    remote: true,
    supportsDuplexBridge: true,
    supportsReadonlyRootfs: false,
    supportsFileSync: true,
  },
  daytona: {
    id: 'daytona',
    remote: true,
    supportsDuplexBridge: true,
    supportsReadonlyRootfs: true,
    supportsFileSync: true,
  },
  modal: {
    id: 'modal',
    remote: true,
    supportsDuplexBridge: false,
    supportsReadonlyRootfs: true,
    supportsFileSync: true,
  },
  kubernetes: {
    id: 'kubernetes',
    remote: true,
    supportsDuplexBridge: true,
    supportsReadonlyRootfs: true,
    supportsFileSync: true,
  },
});

export function createSandboxProviderRegistry() {
  const providers = new Map();

  for (const [id, caps] of Object.entries(BUILTIN_SANDBOX_PROVIDERS)) {
    providers.set(id, {
      id,
      capabilities: () => ({ ...caps }),
    });
  }

  return {
    register(id, impl) {
      if (!id || typeof impl?.capabilities !== 'function') {
        throw new Error('sandbox_provider: id and capabilities() are required');
      }
      providers.set(String(id), { id: String(id), ...impl });
    },

    get(id) {
      return providers.get(String(id || 'docker-local')) ?? null;
    },

    list() {
      return [...providers.values()].map((p) => p.capabilities());
    },

    /**
     * Check whether provider `id` satisfies all requested boolean capability flags.
     */
    qualifies(id, required = {}) {
      const p = this.get(id);
      if (!p) return { ok: false, missing: ['provider_not_found'] };
      const caps = p.capabilities();
      const missing = [];
      for (const [k, need] of Object.entries(required)) {
        if (need && !caps[k]) missing.push(k);
      }
      return { ok: missing.length === 0, missing, capabilities: caps };
    },
  };
}
