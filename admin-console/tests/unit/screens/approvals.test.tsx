import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Approvals from '~/screens/Approvals';
import * as approvalsApi from '~/api/approvals';

vi.mock('~/api/approvals', async () => {
  const actual = await vi.importActual<typeof import('~/api/approvals')>('~/api/approvals');
  return {
    ...actual,
    listApprovals: vi.fn(),
    decideApproval: vi.fn(),
  };
});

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
    await waitFor(() => expect(screen.getByText('apr_1')).toBeInTheDocument());
    expect(screen.getByRole('heading', { name: /Pending approvals/i })).toBeInTheDocument();
    const table = screen.getByRole('table');
    expect(within(table).getByText('ws_test')).toBeInTheDocument();
    expect(within(table).getByText('destructive')).toBeInTheDocument();
    expect(within(table).getByText(/usr_alice → usr_bob/)).toBeInTheDocument();
    expect(screen.getByText('Approve')).toBeInTheDocument();
    expect(screen.getByText('Deny')).toBeInTheDocument();
  });

  it('renders Go PascalCase factory.gate approval without authority_chain and switches filter tabs', async () => {
    vi.mocked(approvalsApi.listApprovals).mockImplementation(async (state) => {
      if (state === 'approved') {
        return {
          items: [
            approvalsApi.normalizeApproval({
              ID: 'apr_done_1',
              WorkspaceID: 'ws_default',
              PrincipalID: 'system:foreman',
              Action: 'factory.gate',
              RiskClass: 'write.shared',
              State: 'approved',
              DecisionBy: 'usr_dev_admin',
              DecisionReason: 'Looks good',
              Payload: { gate: 'human-signoff', stage: 'review', prompt: 'Approve release' },
              CreatedAt: '2026-12-25T10:00:00Z',
              ExpiresAt: '2026-12-26T10:00:00Z',
            }),
          ],
        };
      }
      return {
        items: [
          approvalsApi.normalizeApproval({
            ID: 'apr_pg_1',
            WorkspaceID: 'ws_default',
            PrincipalID: 'system:foreman',
            Action: 'factory.gate',
            RiskClass: 'write.shared',
            State: 'pending',
            Payload: {
              gate: 'human-signoff',
              stage: 'review',
              work_item_id: 'wi_123',
              prompt: 'Xác nhận phê duyệt thay đổi trước khi hoàn tất.',
            },
            CreatedAt: '2026-12-25T10:00:00Z',
            ExpiresAt: '2026-12-26T10:00:00Z',
          }),
        ],
      };
    });
    vi.mocked(approvalsApi.decideApproval).mockResolvedValue({} as never);

    renderApprovals();
    await waitFor(() => expect(screen.getByText('apr_pg_1')).toBeInTheDocument());
    expect(within(screen.getByRole('table')).getByText('ws_default')).toBeInTheDocument();
    expect(screen.getByText('system:foreman')).toBeInTheDocument();
    expect(screen.getByText(/Gate: human-signoff \(review\)/)).toBeInTheDocument();
    expect(screen.getByText('wi_123')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));
    await waitFor(() =>
      expect(approvalsApi.decideApproval).toHaveBeenCalledWith(
        'apr_pg_1',
        'approve',
        'admin console approve',
        undefined,
      ),
    );

    fireEvent.click(screen.getByRole('tab', { name: 'Approved' }));
    await waitFor(() => expect(screen.getByText('apr_done_1')).toBeInTheDocument());
    expect(screen.getByText('usr_dev_admin')).toBeInTheDocument();
    expect(screen.getByText('Looks good')).toBeInTheDocument();
  });
});
