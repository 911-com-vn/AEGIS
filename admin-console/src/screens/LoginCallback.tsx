import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { userManager } from '~/auth/oidcClient';
import { useAuthStore } from '~/api/client';

// /admin/login/callback — processes the OIDC code, captures the user,
// stores the access_token in the global store, redirects to home.
export default function LoginCallback() {
  const navigate = useNavigate();
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    userManager
      .signinRedirectCallback()
      .then((user) => {
        useAuthStore.getState().setToken(
          user.access_token ?? null,
          user.profile?.email ?? null,
        );
        navigate('/admin/approvals', { replace: true });
      })
      .catch((err: unknown) => {
        setError(err instanceof Error ? err.message : String(err));
      });
  }, [navigate]);

  if (error) {
    return (
      <main className="grid min-h-screen place-items-center p-8 text-center">
        <div>
          <h1 className="text-2xl font-semibold text-destructive">Login failed</h1>
          <p className="mt-2 text-muted-foreground">{error}</p>
        </div>
      </main>
    );
  }
  return <div className="grid min-h-screen place-items-center text-muted-foreground">Completing sign-in…</div>;
}
