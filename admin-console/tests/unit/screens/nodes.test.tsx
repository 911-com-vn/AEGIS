import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Nodes from '~/screens/Nodes';
import * as nodesApi from '~/api/nodes';
import * as systemApi from '~/api/system';

vi.mock('~/api/nodes');
vi.mock('~/api/system');

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Nodes screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(systemApi.getNodeMetrics).mockResolvedValue({ items: [] });
    vi.mocked(nodesApi.listNodeRevocations).mockResolvedValue({
      crl: { configured: false, count: 0, serials: [] },
      items: [],
      storage: 'memory',
    });
  });

  it('renders EmptyState when no nodes are connected', async () => {
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    wrap(<Nodes />);
    expect(await screen.findByText(/No nodes connected yet/i)).toBeInTheDocument();
  });

  it('filters nodes, opens details drawer, and toggles standby/active', async () => {
    const now = new Date().toISOString();
    vi.mocked(nodesApi.listNodes).mockResolvedValue({
      items: [
        {
          id: 'node_codex_01',
          status: 'active',
          region: 'local',
          last_heartbeat_at: now,
          active_runs: 1,
          labels: ['engine:codex', 'docker'],
          models: [{ id: 'gpt-5', name: 'GPT-5' }],
          default_model: 'gpt-5',
        },
        {
          id: 'node_agy_01',
          status: 'standby',
          region: 'local',
          last_heartbeat_at: now,
          active_runs: 0,
          labels: ['engine:agy', 'host'],
        },
      ],
    });
    vi.mocked(nodesApi.setNodeActive).mockResolvedValue({
      id: 'node_codex_01',
      status: 'standby',
      region: 'local',
      last_heartbeat_at: now,
      active_runs: 1,
    });

    wrap(<Nodes />);
    expect((await screen.findAllByText('node_codex_01')).length).toBeGreaterThan(0);

    fireEvent.change(screen.getByLabelText('Filter node status'), { target: { value: 'active' } });
    expect(screen.queryByText('node_agy_01')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Set standby' }));
    await waitFor(() => {
      expect(nodesApi.setNodeActive).toHaveBeenCalledWith('node_codex_01', false);
    });

    fireEvent.click(screen.getByRole('button', { name: 'Details' }));
    expect(await screen.findByLabelText(/Node details for node_codex_01/i)).toBeInTheDocument();
    expect(screen.getAllByText('gpt-5').length).toBeGreaterThan(0);
  });
});
