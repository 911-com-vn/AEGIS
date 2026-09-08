import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Approvals from '~/screens/Approvals';
import * as approvalsApi from '~/api/approvals';

vi.mock('~/api/approvals');

const mockApprovals = (items: unknown[]) => {
  vi.mocked(approvalsApi.listApprovals).mockResolvedValue({ items } as never);
};

const renderApprovals = () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <Approvals />
      </MemoryRouter>
    </QueryClientProvider>,
  );
};

describe('Approvals screen', () => {
  beforeEach(() => vi.clearAllMocks());

  it('shows empty state when no approvals', async () => {
    mockApprovals([]);
    renderApprovals();
    await waitFor(() => expect(screen.getByText(/No pending approvals/i)).toBeInTheDocument());
  });

  it('renders a row per approval including risk badge and authority chain', async () => {
    mockApprovals([
      {
        id: 'apr_1',
        workspace_id: 'ws_test',
        principal_id: 'usr_alice',
        action: 'deploy',
        risk_class: 'destructive',
        state: 'pending',
        authority_chain: ['usr_alice', 'usr_bob'],
        payload: { cmd: 'git push origin main' },
        created_at: '2026-09-08T00:00:00Z',
        expires_at: '2026-09-08T01:00:00Z',
      },
    ]);
    renderApprovals();
    await waitFor(() => expect(screen.getByRole('heading', { name: /Pending approvals/i })).toBeInTheDocument());
    expect(screen.getByText('ws_test')).toBeInTheDocument();
    expect(screen.getByText('destructive')).toBeInTheDocument();
    expect(screen.getByText(/usr_alice → usr_bob/)).toBeInTheDocument();
    expect(screen.getByText('Approve')).toBeInTheDocument();
    expect(screen.getByText('Deny')).toBeInTheDocument();
  });
});
