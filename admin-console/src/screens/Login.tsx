import { useEffect, useState } from 'react';
import { useNavigate, useLocation } from 'react-router-dom';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { userManager } from '~/auth/oidcClient';
import { useAuthStore } from '~/api/client';

// /admin/login — kicks the OIDC PKCE redirect. The IDP hits back at
// /admin/login/callback which restores the user; we then route the
// user onward to the originally-requested path.
export default function Login() {
  const navigate = useNavigate();
  const location = useLocation();
  const [devToken, setDevToken] = useState('');
  const [oidcError, setOidcError] = useState<string | null>(null);
  const [oidcLoading, setOidcLoading] = useState(false);
  const [devOpen, setDevOpen] = useState(false);
  const [devAuthEnabled, setDevAuthEnabled] = useState(false);
  const [devLoading, setDevLoading] = useState(false);

  const fromState = (location.state as { from?: string } | null)?.from;
  const targetPath =
    fromState && fromState.startsWith('/admin/') && !fromState.startsWith('/admin/login')
      ? fromState
      : '/admin/approvals';

  useEffect(() => {
    let cancelled = false;
    if (typeof fetch === 'function') {
      fetch('/api/dev-auth/status', { cache: 'no-store' })
        .then((res) => (res.ok ? res.json() : null))
        .then((data: { enabled?: boolean } | null) => {
          if (!cancelled && data?.enabled === true) {
            setDevAuthEnabled(true);
          }
        })
        .catch(() => {
          // Dev auth probe is best-effort; stay hidden when unavailable.
        });
    }
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (useAuthStore.getState().token) {
      navigate(targetPath, { replace: true });
      return;
    }
    // If the user already has a session (e.g. after silent renew),
    // skip the login and route to the home.
    userManager
      .getUser()
      .then((user) => {
        if (user && !user.expired) {
          useAuthStore.getState().setToken(
            user.access_token ?? null,
            user.profile?.email ?? null,
          );
          navigate(targetPath, { replace: true });
        }
      })
      .catch(() => {
        // Ignore discovery/storage errors on initial check
      });
  }, [navigate, targetPath]);

  async function startLogin() {
    setOidcError(null);
    setOidcLoading(true);
    try {
      await userManager.signinRedirect({ state: targetPath });
    } catch (err: unknown) {
      const detail = err instanceof Error ? err.message : String(err);
      setOidcError(
        `OIDC sign-in failed (${detail}). Ensure Keycloak/OIDC is running and VITE_OIDC_AUTHORITY was set at build time — or use Bearer token (dev) below.`,
      );
      setDevOpen(true);
    } finally {
      setOidcLoading(false);
    }
  }

  async function handleDevSignIn() {
    setOidcError(null);
    setDevLoading(true);
    try {
      const res = await fetch('/api/dev-auth/token', {
        method: 'POST',
        cache: 'no-store',
      });
      if (!res.ok) {
        const text = await res.text().catch(() => '');
        throw new Error(`HTTP ${res.status}${text ? `: ${text}` : ''}`);
      }
      const data = (await res.json()) as { token?: string; email?: string };
      const tok = (data.token ?? '').trim();
      if (!tok) {
        throw new Error('empty token returned by /api/dev-auth/token');
      }
      window.sessionStorage.setItem('aegis.dev.token', tok);
      useAuthStore.getState().setToken(tok, data.email ?? 'dev@local');
      navigate(targetPath, { replace: true });
    } catch (err: unknown) {
      const detail = err instanceof Error ? err.message : String(err);
      setOidcError(`Dev sign-in failed (${detail}).`);
      setDevOpen(true);
    } finally {
      setDevLoading(false);
    }
  }

  function applyDevToken(e: React.FormEvent) {
    e.preventDefault();
    const tok = devToken.trim();
    if (!tok) return;
    window.sessionStorage.setItem('aegis.dev.token', tok);
    useAuthStore.getState().setToken(tok, 'dev@local');
    navigate(targetPath, { replace: true });
  }

  return (
    <main className="grid min-h-screen place-items-center p-8">
      <div className="w-full max-w-sm space-y-6 text-center">
        <h1 className="text-3xl font-semibold">AEGIS Admin Console</h1>
        <p className="text-muted-foreground">
          Sign in with your AEGIS identity to manage approvals, principals,
          workspaces, nodes, and audit.
        </p>
        <div className="space-y-2">
          <Button
            onClick={startLogin}
            disabled={oidcLoading || devLoading}
            className="w-full"
          >
            {oidcLoading ? 'Redirecting…' : 'Sign in'}
          </Button>
          {devAuthEnabled ? (
            <Button
              type="button"
              variant="secondary"
              onClick={handleDevSignIn}
              disabled={devLoading || oidcLoading}
              className="w-full"
            >
              {devLoading ? 'Signing in…' : 'Dev sign-in (local)'}
            </Button>
          ) : null}
        </div>
        {oidcError ? (
          <div
            role="alert"
            className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-left text-xs text-destructive"
          >
            {oidcError}
          </div>
        ) : null}
        <details
          open={devOpen}
          onToggle={(e) => setDevOpen(e.currentTarget.open)}
          className="text-left border border-border rounded-md p-3 text-sm"
        >
          <summary className="cursor-pointer text-muted-foreground">
            Sign in with Bearer token (dev)
          </summary>
          <form onSubmit={applyDevToken} className="mt-3 space-y-2">
            <Input
              type="password"
              value={devToken}
              onChange={(e) => setDevToken(e.target.value)}
              placeholder="Paste bearer token"
            />
            <Button type="submit" variant="outline" className="w-full">
              Continue with token
            </Button>
          </form>
        </details>
      </div>
    </main>
  );
}
