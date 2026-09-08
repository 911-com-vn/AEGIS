import { test, expect } from '@playwright/test';

const SCREENS = [
  { path: '/admin/approvals', heading: 'Pending approvals' },
  { path: '/admin/runs',       heading: 'Runs' },
  { path: '/admin/principals', heading: 'Principals' },
  { path: '/admin/workspaces', heading: 'Workspaces' },
  { path: '/admin/nodes',      heading: 'Nodes' },
  { path: '/admin/audit',      heading: 'Audit' },
];

// Seed sessionStorage with a fake Bearer whose claims include the
// agent.admin.console flag. OIDC login requires a real Keycloak in CI;
// this bypass is used by e2e tests.
test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    const b64url = (s: string) =>
      btoa(JSON.stringify(s)).replace(/=/g, '').replace(/\+/g, '-').replace(/\//g, '_');
    const claims = b64url(JSON.stringify({ flags: ['agent.admin.console'], email: 'admin@aegis.local' }));
    const fakeJwt = `header.${claims}.signature`;
    sessionStorage.setItem(
      `oidc.user:aegis-admin-console:${window.location.origin}/realms/aegis`,
      JSON.stringify({
        access_token: fakeJwt,
        id_token: fakeJwt,
        profile: { email: 'admin@aegis.local', flags: ['agent.admin.console'] },
        expires_at: Math.floor(Date.now() / 1000) + 3600,
      }),
    );
  });
});

for (const s of SCREENS) {
  test(`renders ${s.path}`, async ({ page }) => {
    await page.goto(s.path);
    await expect(page.getByRole('heading', { name: s.heading })).toBeVisible({ timeout: 5000 });
  });
}
