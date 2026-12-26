import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AppShell } from '~/components/AppShell';
import Login from '~/screens/Login';
import NotFound from '~/screens/NotFound';
import Runs from '~/screens/Runs';
import { ApiError, useAuthStore } from '~/api/client';
import * as runsApi from '~/api/runs';
import { userManager } from '~/auth/oidcClient';

vi.mock('~/api/runs');

describe('Admin console auth guard, OIDC error UI, 401 banner, and 404', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.getState().setToken(null, null);
    window.sessionStorage.clear();
  });

  it('redirects unauthenticated /admin visits to /admin/login', () => {
    render(
      <MemoryRouter initialEntries={['/admin/nodes']}>
        <Routes>
          <Route path="/admin/login" element={<div>Login Page</div>} />
          <Route path="/admin" element={<AppShell />}>
            <Route path="nodes" element={<div>Nodes Page</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByText('Login Page')).toBeInTheDocument();
    expect(screen.queryByText('Nodes Page')).not.toBeInTheDocument();
  });

  it('renders AppShell with Factories link when authenticated', () => {
    useAuthStore.getState().setToken('tok_123', 'admin@aegis.local');
    vi.mocked(runsApi.getAttention).mockResolvedValue({ items: [], counts: { approvals: 0, failed_runs: 0, total: 0 } });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/nodes']}>
          <Routes>
            <Route path="/admin" element={<AppShell />}>
              <Route path="nodes" element={<div>Nodes Page</div>} />
            </Route>
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.getByText('Nodes Page')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Factories' })).toBeInTheDocument();
    expect(screen.getByText('admin@aegis.local')).toBeInTheDocument();
  });

  it('shows visible error alert and expands dev token form when OIDC sign-in fails', async () => {
    vi.spyOn(userManager, 'getUser').mockResolvedValue(null);
    vi.spyOn(userManager, 'signinRedirect').mockRejectedValue(new Error('404 Not Found'));
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(new Response('', { status: 404 }));

    render(
      <MemoryRouter initialEntries={['/admin/login']}>
        <Routes>
          <Route path="/admin/login" element={<Login />} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(/OIDC sign-in failed/i),
    );
    expect(screen.getByPlaceholderText('Paste bearer token')).toBeVisible();
    expect(screen.queryByRole('button', { name: /Dev sign-in/i })).not.toBeInTheDocument();
    fetchSpy.mockRestore();
  });

  it('shows Dev sign-in button when /api/dev-auth/status is enabled and logs in on click', async () => {
    vi.spyOn(userManager, 'getUser').mockResolvedValue(null);
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('/api/dev-auth/status')) {
        return new Response(JSON.stringify({ enabled: true, mode: 'dev-mock' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/dev-auth/token')) {
        return new Response(
          JSON.stringify({ token: 'dev_tok_xyz', email: 'dev@local' }),
          {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      return new Response('', { status: 404 });
    });

    render(
      <MemoryRouter initialEntries={['/admin/login']}>
        <Routes>
          <Route path="/admin/login" element={<Login />} />
          <Route path="/admin/approvals" element={<div>Approvals Home</div>} />
        </Routes>
      </MemoryRouter>,
    );

    const devBtn = await screen.findByRole('button', { name: /Dev sign-in/i });
    fireEvent.click(devBtn);

    await waitFor(() =>
      expect(screen.getByText('Approvals Home')).toBeInTheDocument(),
    );
    expect(useAuthStore.getState().token).toBe('dev_tok_xyz');
    expect(window.sessionStorage.getItem('aegis.dev.token')).toBe('dev_tok_xyz');
    fetchSpy.mockRestore();
  });

  it('renders 401 error banner instead of misleading empty state on Runs', async () => {
    vi.mocked(runsApi.listRuns).mockRejectedValue(
      new ApiError(401, '401 Unauthorized: missing bearer token'),
    );
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <Runs />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(/Failed to load runs/i),
    );
    expect(screen.getByRole('link', { name: /Sign in again/i })).toBeInTheDocument();
    expect(screen.queryByText(/No runs yet/i)).not.toBeInTheDocument();
  });

  it('renders friendly NotFound screen with back link', () => {
    render(
      <MemoryRouter initialEntries={['/admin/metrics']}>
        <NotFound />
      </MemoryRouter>,
    );
    expect(screen.getByRole('heading', { name: /Page not found/i })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Back to Approvals/i })).toHaveAttribute(
      'href',
      '/admin/approvals',
    );
  });
});
