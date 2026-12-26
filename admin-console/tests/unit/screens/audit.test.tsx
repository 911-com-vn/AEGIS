import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Audit from '~/screens/Audit';
import * as auditApi from '~/api/audit';

vi.mock('~/api/audit');

function wrap(initialEntries: string[] = ['/admin/audit']) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={initialEntries}>
        <Audit />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Audit screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(auditApi.searchAudit).mockResolvedValue({
      items: [
        {
          id: 'aud_1',
          ts: '2026-12-26T01:00:00Z',
          principal_id: 'usr_admin',
          workspace_id: 'ws_default',
          action: 'approval.decide',
          outcome: 'ok',
          approval_id: 'apr_123',
          authority_chain: ['usr_admin'],
          row_hash: 'abcdef123456',
          prev_hash: '000000',
        },
      ],
    });
  });

  it('pre-filters from URL params and renders Until filter', async () => {
    wrap(['/admin/audit?workspace=ws_default&actor=usr_admin']);
    await waitFor(() => {
      expect(auditApi.searchAudit).toHaveBeenCalledWith(
        expect.objectContaining({ workspace: 'ws_default', actor: 'usr_admin' }),
      );
    });
    expect(screen.getByLabelText('Until')).toBeInTheDocument();
  });

  it('verifies hash chain and opens detail drawer', async () => {
    vi.mocked(auditApi.verifyAuditChain).mockResolvedValue({
      ok: true,
      checked: 42,
      broken_at: -1,
      verified_at: '2026-12-26T01:05:00Z',
    });

    wrap();
    expect(await screen.findByText('approval.decide')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Verify hash chain' }));
    expect(await screen.findByText(/Hash chain intact/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Details' }));
    expect(await screen.findByLabelText(/Audit event details aud_1/i)).toBeInTheDocument();
    expect(screen.getByText('abcdef123456')).toBeInTheDocument();
  });
});
