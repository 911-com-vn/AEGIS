import { useEffect, useState } from 'react';
import { userManager } from './oidcClient';
import { useAuthStore } from '~/api/client';

interface AuthProviderProps {
  children: React.ReactNode;
}

// Hydrates the auth store from any existing OIDC session in sessionStorage
// (so a tab refresh keeps the user logged in until expiry). Also kicks
// off silent renew on mount.
export function AuthProvider({ children }: AuthProviderProps) {
  const [ready, setReady] = useState(false);

  useEffect(() => {
    let cancelled = false;
    userManager
      .getUser()
      .then((user) => {
        if (cancelled) return;
        if (user && !user.expired) {
          useAuthStore.getState().setToken(
            user.access_token ?? null,
            user.profile?.email ?? null,
          );
        }
      })
      .catch((err: unknown) => {
        // Logged but never thrown — UI still renders Login screen if no user.
        console.warn('AuthProvider.getUser failed', err);
      })
      .finally(() => {
        if (!cancelled) setReady(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  if (!ready) {
    return (
      <div className="grid min-h-screen place-items-center text-muted-foreground">
        Loading…
      </div>
    );
  }
  return <>{children}</>;
}
