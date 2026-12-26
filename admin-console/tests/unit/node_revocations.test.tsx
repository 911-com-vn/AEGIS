import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { NodeCertRevocationsPanel } from '~/components/NodeCertRevocationsPanel';
import * as nodesApi from '~/api/nodes';

vi.mock('~/api/nodes');

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('NodeCertRevocationsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists CRL and admin revocations, revokes a serial, and reloads CRL', async () => {
    vi.mocked(nodesApi.listNodeRevocations).mockResolvedValue({
      crl: {
        configured: true,
        path: '/etc/aegis/crl.pem',
        last_checked_at: '2026-12-26T10:00:00Z',
        count: 1,
        serials: ['AA11'],
      },
      items: [
        {
          serial_dec: '6699',
          serial_hex: '1A2B',
          node_id: 'node_old_01',
          reason: 'retired',
          revoked_by: 'usr_admin',
          revoked_at: '2026-12-26T09:00:00Z',
        },
      ],
      storage: 'postgres',
    });
    vi.mocked(nodesApi.revokeNodeCert).mockResolvedValue({
      serial_dec: '255',
      serial_hex: 'FF',
      node_id: 'node_claude_01',
      reason: 'rotated',
      revoked_by: 'usr_admin',
      revoked_at: '2026-12-26T10:05:00Z',
    });
    vi.mocked(nodesApi.reloadNodeCRL).mockResolvedValue({
      crl: { configured: true, count: 2, serials: ['AA11', 'BB22'] },
      items: [],
      storage: 'postgres',
    });

    wrap(<NodeCertRevocationsPanel prefillNodeId="node_claude_01" />);
    expect(await screen.findByText('AA11')).toBeInTheDocument();
    expect(screen.getByText('1A2B')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(/Serial/i), { target: { value: '0xFF' } });
    fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'rotated' } });
    fireEvent.click(screen.getByRole('button', { name: 'Revoke certificate' }));
    await waitFor(() => {
      expect(nodesApi.revokeNodeCert).toHaveBeenCalledWith({
        serial: '0xFF',
        node_id: 'node_claude_01',
        reason: 'rotated',
      });
    });

    fireEvent.click(screen.getByRole('button', { name: 'Reload CRL' }));
    await waitFor(() => {
      expect(nodesApi.reloadNodeCRL).toHaveBeenCalled();
    });
  });
});
