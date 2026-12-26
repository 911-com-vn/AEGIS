import { UserManager, WebStorageStateStore } from 'oidc-client-ts';

// The authority decides which IdP receives the login, so it must never come
// from the URL: a crafted /admin/login?authority=... link would send admins to
// an attacker's IdP. Set VITE_OIDC_AUTHORITY at build time to override.
const authority =
  (import.meta.env.VITE_OIDC_AUTHORITY as string | undefined) ||
  `${window.location.origin}/realms/aegis`;

// Earlier builds persisted the ?authority= value here; drop it.
window.localStorage.removeItem('aegis.oidc.authority');

export const userManager = new UserManager({
  authority,
  client_id: 'aegis-admin-console',
  redirect_uri: `${window.location.origin}/admin/login/callback`,
  response_type: 'code',
  scope: 'openid profile email',
  // localStorage (not sessionStorage): the OIDC user must survive a full page
  // reload and be visible to every tab, otherwise a reload right after login
  // loses the session and every admin screen 401s back to its empty state.
  userStore: new WebStorageStateStore({ store: window.localStorage }),
  automaticSilentRenew: true,
  silent_redirect_uri: `${window.location.origin}/admin/login/silent`,
  // NO partial `metadata` override: supplying one makes oidc-client-ts treat
  // it as the complete discovery document, so signinRedirect() throws
  // "Metadata does not contain property authorization_endpoint" and the login
  // button silently does nothing (the rejection was swallowed). Fetching the
  // real discovery document from the realm is the correct behaviour.
});
