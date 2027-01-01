import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { BurstStatusCard } from './BurstStatusCard';

vi.mock('~/api/burst', () => ({
  getBurstStatus: vi.fn(),
  drainBurstMachines: vi.fn(),
}));

import { drainBurstMachines, getBurstStatus } from '~/api/burst';

function renderCard() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <BurstStatusCard />
    </QueryClientProvider>,
  );
}

describe('BurstStatusCard', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders disabled hint when burst is off', async () => {
    vi.mocked(getBurstStatus).mockResolvedValue({
      enabled: false,
      provider: 'none',
      max_machines: 0,
      queue_threshold: 0,
      active_count: 0,
      spawned_total: 0,
      reaped_total: 0,
      instances: [],
      evaluated_at: '2027-01-01T00:00:00Z',
    });
    renderCard();
    const card = await screen.findByTestId('burst-status-card');
    expect(card.textContent).toContain('Disabled');
    expect(card.textContent).toContain('AEGIS_BURST_PROVIDER=fly');
  });

  it('renders active machines and triggers drain mutation', async () => {
    vi.mocked(getBurstStatus).mockResolvedValue({
      enabled: true,
      provider: 'fly',
      region: 'sin',
      max_machines: 5,
      queue_threshold: 2,
      active_count: 1,
      spawned_total: 3,
      reaped_total: 2,
      instances: [
        {
          id: 'm_1',
          node_id: 'node_burst_fly_abcd',
          provider: 'fly',
          region: 'sin',
          state: 'started',
          created_at: '2027-01-01T00:00:00Z',
        },
      ],
      evaluated_at: '2027-01-01T00:00:00Z',
    });
    vi.mocked(drainBurstMachines).mockResolvedValue({ ok: true, destroyed: 1 });

    renderCard();
    const btn = await screen.findByText('Drain all (1)');
    expect(screen.getByText('node_burst_fly_abcd')).toBeTruthy();
    fireEvent.click(btn);
    await waitFor(() => {
      expect(drainBurstMachines).toHaveBeenCalledTimes(1);
    });
  });
});
