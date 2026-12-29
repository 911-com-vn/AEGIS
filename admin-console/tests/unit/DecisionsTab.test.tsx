import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { DecisionsTab } from '~/components/factory/DecisionsTab';
import * as decisions from '~/api/decisions';

vi.mock('~/api/decisions');

const entry: decisions.Decision = {
  id: 1, factory_id: 'fac_1', work_item_id: 'wi_1', decision: 'Merged #7', reasoning: '', context: '', outcome: '',
  made_by_kind: 'human', made_by: 'github:owner', link: 'https://github.com/a/b/pull/7', created_at: '2026-12-29T12:00:00Z',
};

describe('DecisionsTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(decisions.addDecision).mockResolvedValue({ id: 9 });
    vi.mocked(decisions.listDecisions).mockImplementation(async (_ws, f) =>
      f.before
        ? { items: [{ ...entry, id: 0.5, decision: 'Oldest', link: 'javascript:alert(1)', later: [] }] }
        : {
            items: [{ ...entry, later: [{ ...entry, id: 2, about: 1, decision: 'Reverted #7', outcome: 'It broke', made_by_kind: 'system' }] }],
            next_before: 1,
          },
    );
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <DecisionsTab factoryId="fac_1" workspaceId="ws_1" />
      </QueryClientProvider>,
    );
  });

  it('shows what came later under the first decision, and more on demand', async () => {
    const later = await screen.findByLabelText('Về sau');
    expect(within(later).getByText('Reverted #7')).toBeInTheDocument();
    expect(within(later).queryByText('Merged #7')).toBeNull();
    fireEvent.click(screen.getByText('Xem thêm'));
    expect(await screen.findByText('Oldest')).toBeInTheDocument();
    expect(screen.getAllByText('Liên kết')).toHaveLength(2);
  });

  it('searches the factory or the workspace', async () => {
    fireEvent.change(await screen.findByLabelText('Tìm quyết định'), { target: { value: ' invoices ' } });
    fireEvent.click(screen.getByText('Tìm'));
    fireEvent.click(screen.getByLabelText('Cả workspace'));
    fireEvent.change(screen.getByLabelText('Ai quyết định'), { target: { value: 'agent' } });
    await waitFor(() =>
      expect(decisions.listDecisions).toHaveBeenLastCalledWith('ws_1', { factory_id: '', made_by_kind: 'agent', q: 'invoices', before: 0 }),
    );
  });

  it('adds an outcome to the first decision', async () => {
    fireEvent.click(await screen.findByText('Thêm kết quả'));
    fireEvent.change(screen.getByLabelText('Điều đã xảy ra hoặc đổi lại'), { target: { value: 'Works now' } });
    fireEvent.click(screen.getByText('Ghi lại'));
    await waitFor(() =>
      expect(decisions.addDecision).toHaveBeenCalledWith('ws_1', { factory_id: 'fac_1', about: 1, decision: 'Works now', reasoning: '', outcome: '' }),
    );
  });
});
