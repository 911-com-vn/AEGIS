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
    // signinCallback() dispatches on the stored state, so one handler serves
    // the code callback, the silent-renew iframe and the popup flow.
    userManager
      .signinCallback()
      .then((user) => {
        // signinCallback resolves undefined on flows that carry no user (the
        // silent iframe being one) - only land a real token.
        if (user && user.access_token) {
          useAuthStore.getState().setToken(
            user.access_token,
            user.profile?.email ?? null,
          );
          // Persist explicitly: rely on the UserManager to have written the
          // user to its store is not enough on some builds (the write has
          // been observed to land nowhere), and a reload that finds no
          // session 401s every admin screen back to its empty state.
          userManager
            .storeUser(user)
            .catch((e: unknown) => console.warn('storeUser failed', e));
        }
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
