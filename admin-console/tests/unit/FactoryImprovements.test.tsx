import { describe, it, expect, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import FactoryImprovements from '~/screens/FactoryImprovements';
import * as improvementsApi from '~/api/improvements';

vi.mock('~/api/improvements');

const renderImprovements = () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/factories/fac_1/improvements']}>
        <Routes>
          <Route path="/admin/factories/:id/improvements" element={<FactoryImprovements />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
};

describe('FactoryImprovements screen', () => {
  beforeEach(() => vi.clearAllMocks());

  it('lists proposals and triggers manual Run now', async () => {
    vi.mocked(improvementsApi.listImprovements).mockResolvedValue({
      items: [{ id: 'imp_1', worker_slug: 'implementer', status: 'proposed', failure_count: 25, created_at: '2026-12-22T00:00:00Z' }],
    });
    vi.mocked(improvementsApi.runImprovementNow).mockResolvedValue({ proposals: [] });
    renderImprovements();
    await waitFor(() => expect(screen.getByText('imp_1')).toBeInTheDocument());
    expect(screen.getByText('implementer')).toBeInTheDocument();
    fireEvent.click(screen.getByText('Run now'));
    await waitFor(() => expect(improvementsApi.runImprovementNow).toHaveBeenCalledWith('fac_1'));
  });
});
