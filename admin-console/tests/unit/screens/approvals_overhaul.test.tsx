import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import Approvals from '~/screens/Approvals';
import ApprovalDetail from '~/screens/ApprovalDetail';
import type { Approval } from '~/api/types';

const mockListApprovals = vi.fn();
const mockGetApproval = vi.fn();
const mockDecideApproval = vi.fn();
const mockGetMe = vi.fn();
const mockListCards = vi.fn();
const mockGetAutoPolicy = vi.fn();
const mockSetAutoPolicy = vi.fn();
const mockListWorkspaces = vi.fn();
const mockListPrincipals = vi.fn();

vi.mock('~/api/approvals', async () => {
  const actual = await vi.importActual<typeof import('~/api/approvals')>('~/api/approvals');
  return {
    ...actual,
    listApprovals: (...args: unknown[]) => mockListApprovals(...args),
    getApproval: (...args: unknown[]) => mockGetApproval(...args),
    decideApproval: (...args: unknown[]) => mockDecideApproval(...args),
    getCurrentPrincipal: (...args: unknown[]) => mockGetMe(...args),
    listApprovalCards: (...args: unknown[]) => mockListCards(...args),
    getApprovalAutoPolicy: (...args: unknown[]) => mockGetAutoPolicy(...args),
    setApprovalAutoPolicy: (...args: unknown[]) => mockSetAutoPolicy(...args),
  };
});

vi.mock('~/api/workspaces', () => ({
  listWorkspaces: (...args: unknown[]) => mockListWorkspaces(...args),
}));

vi.mock('~/api/principals', () => ({
  listPrincipals: (...args: unknown[]) => mockListPrincipals(...args),
}));

function renderAt(path = '/admin/approvals') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/admin/approvals" element={<Approvals />} />
          <Route path="/admin/approvals/:id" element={<ApprovalDetail />} />
          <Route path="/admin/runs/:id" element={<div>Run detail page</div>} />
          <Route path="/admin/factories/:id/improvements" element={<div>Improvements page</div>} />
          <Route path="/admin/audit" element={<div>Audit page</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const sampleDestructive: Approval = {
  id: 'apr_dest_1',
  task_id: 'tsk_1',
  run_id: 'run_1',
  workspace_id: 'ws_1',
  principal_id: 'agt_1',
  action: 'db.drop',
  risk_class: 'destructive',
  state: 'pending',
  authority_chain: ['usr_other', 'agt_1'],
  command_hash: 'abcdef1234567890',
  nonce: 'nonce123',
  payload: { command: 'DROP TABLE temp_data' },
  created_at: new Date(Date.now() - 2 * 3600_000).toISOString(),
  expires_at: new Date(Date.now() + 10 * 60_000).toISOString(),
};

describe('Approvals UI overhaul', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.setItem('aegis:locale', 'en');
    window.sessionStorage.clear();
    mockGetMe.mockResolvedValue({ id: 'usr_admin', kind: 'human', flags: [], workspaces: ['ws_1'] });
    mockListWorkspaces.mockResolvedValue({ items: [{ id: 'ws_1', display_name: 'WS 1', datasource_id: '' }] });
    mockListCards.mockResolvedValue({ cards: [], storage: 'postgres' });
    mockListPrincipals.mockResolvedValue({ items: [] });
    mockDecideApproval.mockResolvedValue({ ...sampleDestructive, state: 'approved' });
  });

  it('requires exact typed confirmation before approving destructive requests (S4)', async () => {
    mockListApprovals.mockResolvedValue({ items: [sampleDestructive] });
    renderAt('/admin/approvals');

    await screen.findByText('apr_dest_1');
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }));

    const confirmBtn = await screen.findByRole('button', { name: 'Confirm destructive approve' });
    expect(confirmBtn).toBeDisabled();

    const input = screen.getByLabelText('Confirmation text');
    fireEvent.change(input, { target: { value: 'WRONG' } });
    expect(confirmBtn).toBeDisabled();

    fireEvent.change(input, { target: { value: 'APPROVE apr_dest_1' } });
    expect(confirmBtn).not.toBeDisabled();
    fireEvent.click(confirmBtn);

    await waitFor(() => {
      expect(mockDecideApproval).toHaveBeenCalledWith(
        'apr_dest_1',
        'approve',
        'admin console approve',
        expect.objectContaining({
          commandHash: 'abcdef1234567890',
          nonce: 'nonce123',
          confirmText: 'APPROVE apr_dest_1',
        }),
      );
    });
  });

  it('disables buttons proactively on self-approval (A8)', async () => {
    mockGetMe.mockResolvedValue({ id: 'usr_other', kind: 'human', flags: [], workspaces: ['ws_1'] });
    mockListApprovals.mockResolvedValue({ items: [sampleDestructive] });
    renderAt('/admin/approvals');

    await screen.findByText(/Self-approval forbidden/i);
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Deny' })).toBeDisabled();
  });

  it('renders factory.improvement card, egress badge, fatigue banner (A9), and Vietnamese locale', async () => {
    window.localStorage.setItem('aegis:locale', 'vi');
    const items: Approval[] = [
      {
        id: 'apr_imp_1',
        task_id: 'tsk_noisy',
        run_id: 'run_imp',
        workspace_id: 'ws_1',
        principal_id: 'agt_1',
        action: 'factory.improvement',
        risk_class: 'egress',
        state: 'pending',
        authority_chain: ['agt_1'],
        payload: {
          proposal_id: 'prop_9',
          factory_id: 'fac_alpha',
          target: 'worker:planner',
          reviewer_type: 'tech_lead',
        },
        created_at: new Date().toISOString(),
        expires_at: new Date(Date.now() + 3600_000).toISOString(),
      },
    ];
    for (let i = 0; i < 10; i++) {
      items.push({ ...sampleDestructive, id: `apr_spam_${i}`, task_id: 'tsk_noisy' });
    }
    mockListApprovals.mockResolvedValue({ items });
    renderAt('/admin/approvals');

    await screen.findByText(/Cảnh báo quá tải duyệt/i);
    expect(screen.getByText('prop_9')).toBeInTheDocument();
    expect(within(screen.getByRole('table')).getByText('egress')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'fac_alpha' })).toHaveAttribute(
      'href',
      '/admin/factories/fac_alpha/improvements',
    );
  });

  it('switches to Auto-approve policies tab and toggles agent policy', async () => {
    mockListApprovals.mockResolvedValue({ items: [] });
    mockListPrincipals.mockResolvedValue({
      items: [{ id: 'agt_helper', kind: 'agent', display_name: 'Helper', flags: [], suspended: false }],
    });
    mockGetAutoPolicy.mockResolvedValue({ agent_id: 'agt_helper', auto_approve: false, storage: 'postgres' });
    mockSetAutoPolicy.mockResolvedValue({ agent_id: 'agt_helper', auto_approve: true, storage: 'postgres' });

    renderAt('/admin/approvals?tab=policies');

    await screen.findByText('agt_helper');
    fireEvent.click(await screen.findByRole('button', { name: 'Enable' }));
    await waitFor(() => {
      expect(mockSetAutoPolicy).toHaveBeenCalledWith('agt_helper', true);
    });
  });

  it('renders ApprovalDetail route with binding info', async () => {
    mockGetApproval.mockResolvedValue(sampleDestructive);
    renderAt('/admin/approvals/apr_dest_1');

    await screen.findByText('abcdef1234567890');
    expect(screen.getByText('nonce123')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'run_1' })).toHaveAttribute('href', '/admin/runs/run_1');
  });
});
