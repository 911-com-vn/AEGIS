// node-daemon/host_malloc_tunables.mjs — F17-Δ7 #35:
// Set glibc malloc mmap threshold for Linux/WSL host daemons (~40MB RSS saved)
// and strip it before spawning child agents/shells/git (adapted from Orca
// `src/main/memory/host-malloc-tunables.ts`).

export const HOST_MALLOC_TUNABLES = 'glibc.malloc.mmap_threshold=16384';
export const GLIBC_TUNABLES_ENV = 'GLIBC_TUNABLES';
export const HOST_MALLOC_TUNABLES_MARKER = 'AEGIS_HOST_MALLOC_TUNABLES';

export function applyHostMallocTunables(env = {}) {
  if (env[GLIBC_TUNABLES_ENV]) return { ...env };
  return {
    ...env,
    [GLIBC_TUNABLES_ENV]: HOST_MALLOC_TUNABLES,
    [HOST_MALLOC_TUNABLES_MARKER]: HOST_MALLOC_TUNABLES,
  };
}

export function stripHostMallocTunablesForChild(env = {}) {
  const out = { ...env };
  if (out[HOST_MALLOC_TUNABLES_MARKER]) {
    if (out[GLIBC_TUNABLES_ENV] === out[HOST_MALLOC_TUNABLES_MARKER]) {
      delete out[GLIBC_TUNABLES_ENV];
    }
    delete out[HOST_MALLOC_TUNABLES_MARKER];
  }
  return out;
}
