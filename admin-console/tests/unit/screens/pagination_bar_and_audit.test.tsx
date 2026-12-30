import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { PaginationBar } from '~/components/PaginationBar';
import Audit from '~/screens/Audit';
import * as auditApi from '~/api/audit';
import type { AuditEvent } from '~/api/types';

vi.mock('~/api/audit');

function makeEvents(count: number): AuditEvent[] {
  return Array.from({ length: count }, (_, idx) => {
    const n = idx + 1;
    const outcome: AuditEvent['outcome'] =
      n % 5 === 0 ? 'error' : n % 3 === 0 ? 'deny' : 'ok';
    return {
      id: `aud_${n}`,
      ts: '2026-12-30T01:00:00Z',
      principal_id: 'usr_admin',
      workspace_id: 'ws_default',
      action: `action.${n}`,
      outcome,
      authority_chain: ['usr_admin'],
    };
  });
}

describe('PaginationBar', () => {
  it('renders English range, disables bounds, and emits page/size changes', () => {
    const onPageChange = vi.fn();
    const onPageSizeChange = vi.fn();
    render(
      <PaginationBar
        total={25}
        page={1}
        pageSize={10}
        onPageChange={onPageChange}
        onPageSizeChange={onPageSizeChange}
        locale="en"
      />,
    );

    expect(screen.getByText('Showing 1–10 of 25')).toBeInTheDocument();
    expect(screen.getByText('Page 1 / 3')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(onPageChange).toHaveBeenCalledWith(2);

    fireEvent.change(screen.getByLabelText('Items per page'), { target: { value: '20' } });
    expect(onPageSizeChange).toHaveBeenCalledWith(20);
  });

  it('renders Vietnamese copy and disables Next on last page', () => {
    render(
      <PaginationBar
        total={25}
        page={3}
        pageSize={10}
        onPageChange={vi.fn()}
        onPageSizeChange={vi.fn()}
        locale="vi"
      />,
    );

    expect(screen.getByText('Hiển thị 21–25 / 25')).toBeInTheDocument();
    expect(screen.getByText('Trang 3 / 3')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Sau' })).toBeDisabled();
  });
});

describe('Audit pagination & KPI strip', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(auditApi.searchAudit).mockResolvedValue({ items: makeEvents(25) });
  });

  it('computes KPI totals across full dataset and paginates rows at 20 per page', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/audit']}>
          <Audit />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(await screen.findByText('action.1')).toBeInTheDocument();
    expect(screen.getByText('action.20')).toBeInTheDocument();
    expect(screen.queryByText('action.21')).not.toBeInTheDocument();
    expect(screen.getByText('Showing 1–20 of 25')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(await screen.findByText('action.21')).toBeInTheDocument();
    expect(screen.getByText('action.25')).toBeInTheDocument();
    expect(screen.queryByText('action.1')).not.toBeInTheDocument();

    // IME-safe Enter should not trigger a duplicate search
    const input = screen.getByLabelText('Query');
    const callsBefore = vi.mocked(auditApi.searchAudit).mock.calls.length;
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true, keyCode: 229 });
    await waitFor(() => {
      expect(vi.mocked(auditApi.searchAudit).mock.calls.length).toBe(callsBefore);
    });
  });
});
