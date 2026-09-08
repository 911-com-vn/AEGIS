import { useEffect } from 'react';
import { useNavigate, useLocation } from 'react-router-dom';
import { Button } from '~/components/ui/button';
import { userManager } from '~/auth/oidcClient';
import { useAuthStore } from '~/api/client';

// /admin/login — kicks the OIDC PKCE redirect. The IDP hits back at
// /admin/login/callback which restores the user; we then route the
// user onward to the originally-requested path.
export default function Login() {
  const navigate = useNavigate();
  const location = useLocation();

  useEffect(() => {
    // If the user already has a session (e.g. after silent renew),
    // skip the login and route to the home.
    userManager.getUser().then((user) => {
      if (user && !user.expired) {
        useAuthStore.getState().setToken(
          user.access_token ?? null,
          user.profile?.email ?? null,
        );
        navigate('/admin/approvals', { replace: true });
      }
    });
  }, [navigate]);

  async function startLogin() {
    await userManager.signinRedirect({ state: location.pathname });
  }

  return (
    <main className="grid min-h-screen place-items-center p-8">
      <div className="w-full max-w-sm space-y-6 text-center">
        <h1 className="text-3xl font-semibold">AEGIS Admin Console</h1>
        <p className="text-muted-foreground">
          Sign in with your AEGIS identity to manage approvals, principals,
          workspaces, nodes, and audit.
        </p>
        <Button onClick={startLogin} className="w-full">Sign in</Button>
      </div>
    </main>
  );
}
