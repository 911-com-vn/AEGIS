// Auth hook — wraps the auth store (zustand) so screens can read
// the current token via React idioms. The store is the source of truth;
// api/client.ts reads via `useAuthStore.getState()` so callers don't
// trigger React re-renders on token change.
import { useAuthStore } from '~/api/client';

export function useToken(): string | null {
  return useAuthStore((s) => s.token);
}

export function useAuthEmail(): string | null {
  return useAuthStore((s) => s.email);
}

export function isAuthenticated(): boolean {
  return useAuthStore.getState().token !== null;
}

export function clearAuth(): void {
  window.sessionStorage.removeItem('aegis.dev.token');
  useAuthStore.getState().setToken(null, null);
}
