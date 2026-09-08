import { create } from 'zustand';

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
  get isUnauthorized() {
    return this.status === 401;
  }
  get isForbidden() {
    return this.status === 403;
  }
}

// Token store — populated by AuthProvider after OIDC login.
interface AuthState {
  token: string | null;
  email: string | null;
  setToken: (token: string | null, email?: string | null) => void;
}
export const useAuthStore = create<AuthState>((set) => ({
  token: null,
  email: null,
  setToken: (token, email = null) => set({ token, email }),
}));

const BASE = ''; // same-origin; SPA served at /admin

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = useAuthStore.getState().token;
  const headers = new Headers(init.headers);
  headers.set('Accept', 'application/json');
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }
  const resp = await fetch(BASE + path, { ...init, headers });
  if (!resp.ok) {
    const body = await resp.text().catch(() => '');
    throw new ApiError(resp.status, `${resp.status} ${resp.statusText}: ${body}`);
  }
  if (resp.status === 204) return undefined as T;
  // SSE endpoints return text/event-stream; the caller passes a custom parser
  if (resp.headers.get('content-type')?.includes('text/event-stream')) {
    return resp as unknown as T;
  }
  return (await resp.json()) as T;
}

export const api = (path: string) => `/api/v1${path}`;
