import { QueryClient } from '@tanstack/react-query';
import { ApiError } from '~/api/client';

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: (failureCount, error) => {
        if (
          error instanceof ApiError &&
          (error.isUnauthorized || error.isForbidden || error.status === 404)
        ) {
          return false;
        }
        return failureCount < 2;
      },
      refetchOnWindowFocus: false,
      // F17-Δ16 #232: Pause polling when the browser tab is hidden.
      refetchIntervalInBackground: false,
    },
  },
});

export function isDocumentVisible(): boolean {
  if (typeof document === 'undefined') return true;
  return document.visibilityState !== 'hidden';
}
