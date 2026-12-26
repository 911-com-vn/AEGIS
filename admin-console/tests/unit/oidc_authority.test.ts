import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const KEY = 'aegis.oidc.authority';

async function loadAuthority() {
  vi.resetModules();
  const { userManager } = await import('~/auth/oidcClient');
  return userManager.settings.authority;
}

describe('OIDC authority', () => {
  beforeEach(() => window.localStorage.clear());
  afterEach(() => {
    vi.unstubAllEnvs();
    window.history.replaceState({}, '', '/');
  });

  it('ignores ?authority= and does not persist it', async () => {
    window.history.replaceState({}, '', '/admin/login?authority=https://evil.example/realms/aegis');
    expect(await loadAuthority()).toBe(`${window.location.origin}/realms/aegis`);
    expect(window.localStorage.getItem(KEY)).toBeNull();
  });

  it('ignores and clears a value persisted by an earlier build', async () => {
    window.localStorage.setItem(KEY, 'https://evil.example/realms/aegis');
    expect(await loadAuthority()).toBe(`${window.location.origin}/realms/aegis`);
    expect(window.localStorage.getItem(KEY)).toBeNull();
  });

  it('uses the build-time setting', async () => {
    vi.stubEnv('VITE_OIDC_AUTHORITY', 'https://idp.example/realms/aegis');
    expect(await loadAuthority()).toBe('https://idp.example/realms/aegis');
  });
});
