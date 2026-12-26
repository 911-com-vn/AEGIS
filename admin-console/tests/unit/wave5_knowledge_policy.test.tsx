import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Knowledge from '~/screens/Knowledge';
import { PolicyConfigPanel } from '~/components/PolicyConfigPanel';
import * as knowledgeApi from '~/api/knowledge';

vi.mock('~/api/knowledge');

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Wave 5 Knowledge & Policy Config UI', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('Knowledge browser lists and inspects records', async () => {
    vi.mocked(knowledgeApi.listKnowledgeRecords).mockResolvedValue({
      storage: 'postgres',
      items: [
        {
          id: 11,
          workspace_id: 'ws_eng',
          vault: 'wiki',
          body: 'Use transactional outbox pattern.',
          source: 'docs/arch.md',
          confidence: 0.95,
          token_count: 12,
          created_at: '2026-12-26T10:00:00Z',
        },
      ],
    });

    wrap(<Knowledge />);
    expect(await screen.findByText('Use transactional outbox pattern.')).toBeInTheDocument();
    fireEvent.click(screen.getByText('Use transactional outbox pattern.'));
    expect(await screen.findByText(/Record #11/i)).toBeInTheDocument();
  });

  it('PolicyConfigPanel displays read-only vs editable YAML and saves when enabled', async () => {
    vi.mocked(knowledgeApi.getPolicyConfig).mockResolvedValue({
      path: 'aegis_interceptors.yaml',
      exists: true,
      content: 'version: 1\nhooks: []\n',
      write_enabled: true,
    });
    vi.mocked(knowledgeApi.savePolicyConfig).mockResolvedValue({
      ok: true,
      path: 'aegis_interceptors.yaml',
    });

    wrap(<PolicyConfigPanel />);
    expect(await screen.findByDisplayValue(/version: 1/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Validate & Save' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Save' }));
    await waitFor(() => {
      expect(knowledgeApi.savePolicyConfig).toHaveBeenCalledWith(
        'interceptors',
        'version: 1\nhooks: []\n',
      );
    });
  });
});
