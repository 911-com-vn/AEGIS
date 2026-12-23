import { useEffect, useState } from 'react';
import { userManager } from './oidcClient';
import { useAuthStore } from '~/api/client';

interface AuthProviderProps {
  children: React.ReactNode;
}

// Hydrates the auth store from any existing OIDC session (so a tab refresh
// keeps the user logged in until expiry) AND subscribes to the user-loaded
// event, so a login that completes while the SPA is already mounted (the
// /admin/login/callback client-side navigation) still lands the token in the
// store without needing a full reload.
export function AuthProvider({ children }: AuthProviderProps) {
  const [ready, setReady] = useState(false);

  useEffect(() => {
    let cancelled = false;
    // user-loaded fires whenever oidc-client-ts has a user: right after the
    // callback, on silent renew, and when a restored session is read.
    const onUserLoaded = (user: { access_token?: string; profile?: { email?: string } }) => {
      if (user.access_token) {
        useAuthStore.getState().setToken(
          user.access_token,
          user.profile?.email ?? null,
        );
      }
    };
    userManager.events.addUserLoaded(onUserLoaded);
    userManager
      .getUser()
      .then((user) => {
        if (cancelled) return;
        if (user && !user.expired) {
          useAuthStore.getState().setToken(
            user.access_token ?? null,
            user.profile?.email ?? null,
          );
          return;
        }
        const devTok = window.sessionStorage.getItem('aegis.dev.token');
        if (devTok) {
          useAuthStore.getState().setToken(devTok, 'dev@local');
        }
      })
      .catch((err: unknown) => {
        // Logged but never thrown — UI still renders Login screen if no user.
        console.warn('AuthProvider.getUser failed', err);
        const devTok = window.sessionStorage.getItem('aegis.dev.token');
        if (devTok && !cancelled) {
          useAuthStore.getState().setToken(devTok, 'dev@local');
        }
      })
      .finally(() => {
        if (!cancelled) setReady(true);
      });
    return () => {
      cancelled = true;
      userManager.events.removeUserLoaded(onUserLoaded);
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
