import { UserManager, WebStorageStateStore } from 'oidc-client-ts';

// Resolve the OIDC authority the SAME way on every page load. The ?authority=
// query param is only present on /admin/login, NOT on /admin/login/callback —
// so a plain read would make the callback's UserManager use a different
// authority than the one that started the redirect, and signinCallback()
// fails with "authority mismatch on settings vs. signin state". Stick the
// authority in localStorage on first sight and reuse it thereafter.
const params = new URLSearchParams(window.location.search);
const AUTHORITY_KEY = 'aegis.oidc.authority';
const authority =
  params.get('authority') ??
  window.localStorage.getItem(AUTHORITY_KEY) ??
  (import.meta.env.VITE_OIDC_AUTHORITY as string | undefined) ??
  `${window.location.origin}/realms/aegis`;
if (params.get('authority')) {
  window.localStorage.setItem(AUTHORITY_KEY, authority);
}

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
