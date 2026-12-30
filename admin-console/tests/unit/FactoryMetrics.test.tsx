import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import FactoryMetrics from '~/screens/FactoryMetrics';
import * as metricsApi from '~/api/metrics';

vi.mock('~/api/metrics');

const renderMetrics = () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/factories/fac_1/metrics']}>
        <Routes>
          <Route path="/admin/factories/:id/metrics" element={<FactoryMetrics />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
};

describe('FactoryMetrics screen', () => {
  beforeEach(() => vi.clearAllMocks());

  it('renders null metrics as em dash and shows coverage notes', async () => {
    vi.mocked(metricsApi.getFactoryMetrics).mockResolvedValue({
      factory_id: 'fac_1',
      window: { from: '', to: '', timezone: 'UTC', granularity: 'day' },
      as_of: '2026-12-22T00:00:00Z',
      cached: false,
      spend: { total_usd: 12.5, cost_per_merged_pr_usd: null },
      efficiency: {},
      productivity: {},
      scorers: {},
      autonomy: {},
      adoption: {},
      self_improvement: {},
      coverage: { notes: ['spend_bucketed_by_charge_time'] },
    } as never);
    renderMetrics();
    await waitFor(() => expect(screen.getByText('12.5')).toBeInTheDocument());
    await waitFor(() => expect(screen.getAllByText('—').length).toBeGreaterThan(0));
    expect(screen.getByText(/spend_bucketed_by_charge_time/)).toBeInTheDocument();
  });
});
