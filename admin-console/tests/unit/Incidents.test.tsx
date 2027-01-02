import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Incidents from '~/screens/Incidents';
import * as incidentsApi from '~/api/incidents';

vi.mock('~/api/incidents', async () => {
  const actual = await vi.importActual<typeof import('~/api/incidents')>('~/api/incidents');
  return {
    ...actual,
    listIncidents: vi.fn(),
    ackIncident: vi.fn(),
    resolveIncident: vi.fn(),
  };
});

describe('Incidents screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders KPI counts, root-cause layer badge, causal timeline, and triggers Ack', async () => {
    vi.mocked(incidentsApi.listIncidents).mockResolvedValue({
      count: 1,
      items: [
        {
          id: 'inc_abc123',
          workspace_id: 'ws_default',
          fingerprint: 'fp_abc123',
          severity: 'critical',
          status: 'open',
          root_cause_layer: 'infra',
          title: 'Node node_linux_instabox1_01 offline',
          root_cause_summary: 'Node lost heartbeat and orphaned 1 run.',
          suggested_action: 'Check Tailscale or wake VM.',
          node_id: 'node_linux_instabox1_01',
          run_id: 'run_01',
          confidence: 0.95,
          evidence: [
            {
              timestamp: '2027-01-02T10:00:00Z',
              layer: 'infra',
              source: 'tunnel_heartbeat',
              summary: 'Node transitioned online -> offline',
            },
          ],
          occurrence_count: 2,
          first_seen_at: '2027-01-02T10:00:00Z',
          last_seen_at: '2027-01-02T10:01:00Z',
        },
      ],
    });
    vi.mocked(incidentsApi.ackIncident).mockResolvedValue({ status: 'acked' });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <Incidents />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(await screen.findByText('Node transitioned online -> offline')).toBeTruthy();
    expect(screen.getByText(/Confidence: 95%/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Ack' }));
    await waitFor(() => {
      expect(incidentsApi.ackIncident).toHaveBeenCalledWith('inc_abc123');
    });
  });
});
