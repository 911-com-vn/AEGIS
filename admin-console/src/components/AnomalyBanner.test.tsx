import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AnomalyBanner } from './AnomalyBanner';

vi.mock('~/api/anomalies', () => ({
  getSystemAnomalies: vi.fn(),
}));

import { getSystemAnomalies } from '~/api/anomalies';

function renderBanner() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <AnomalyBanner />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('AnomalyBanner', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders nothing when count is 0', async () => {
    vi.mocked(getSystemAnomalies).mockResolvedValue({
      severity: 'ok',
      count: 0,
      items: [],
      evaluated_at: '2026-12-31T00:00:00Z',
    });
    const { container } = renderBanner();
    await new Promise((r) => setTimeout(r, 20));
    expect(container.querySelector('[data-testid="anomaly-banner"]')).toBeNull();
  });

  it('renders critical banner and expands anomaly details', async () => {
    vi.mocked(getSystemAnomalies).mockResolvedValue({
      severity: 'critical',
      count: 1,
      items: [
        {
          kind: 'engine_quota_cooldown',
          severity: 'critical',
          title: 'Engine "claude" in provider quota/429 cooldown',
          detail: '3 recent quota errors',
          link: '/admin/runs',
          observed_at: '2026-12-31T00:00:00Z',
        },
      ],
      evaluated_at: '2026-12-31T00:00:00Z',
    });
    renderBanner();
    const banner = await screen.findByTestId('anomaly-banner');
    expect(banner.textContent).toContain('Critical fleet alert');
    fireEvent.click(screen.getByText('View details'));
    expect(screen.getByText(/Engine "claude" in provider quota\/429 cooldown/)).toBeTruthy();
  });
});
