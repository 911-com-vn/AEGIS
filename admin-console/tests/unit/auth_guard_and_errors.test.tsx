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
