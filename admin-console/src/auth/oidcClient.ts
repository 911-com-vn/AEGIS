import { UserManager, WebStorageStateStore } from 'oidc-client-ts';

// Discover the OIDC authority from a meta endpoint exposed by the gateway
// (F3 IdentityProvider). Falls back to the same-origin (Keycloak realm
// mounted under /realms/aegis in production; configurable via env).
const params = new URLSearchParams(window.location.search);
const authority =
  params.get('authority') ??
  (import.meta.env.VITE_OIDC_AUTHORITY as string | undefined) ??
  `${window.location.origin}/realms/aegis`;

export const userManager = new UserManager({
  authority,
  client_id: 'aegis-admin-console',
  redirect_uri: `${window.location.origin}/admin/login/callback`,
  response_type: 'code',
  scope: 'openid profile email',
  userStore: new WebStorageStateStore({ store: window.sessionStorage }),
  automaticSilentRenew: true,
  silent_redirect_uri: `${window.location.origin}/admin/login/silent`,
  metadata: {
    // Allow PKCE without client_secret (public client per OIDC spec).
    response_types_supported: ['code'],
  },
});
