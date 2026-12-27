import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { WorkspaceDetailDrawer } from '~/components/WorkspaceDetailDrawer';

vi.mock('~/api/workspaces', async () => {
  const actual = await vi.importActual<typeof import('~/api/workspaces')>('~/api/workspaces');
  return {
    ...actual,
    getWorkspaceSpendLimits: vi.fn().mockResolvedValue({
      workspace_id: 'ws_demo',
      shared_limit_usd: 100,
      default_limit_usd: 25,
      period: 'month',
      overrides: {},
    }),
    listWorkspaceLeases: vi.fn().mockResolvedValue({ items: [], source: 'memory' }),
    updateWorkspaceSpendLimits: vi.fn().mockResolvedValue({
      workspace_id: 'ws_demo',
      shared_limit_usd: 150,
      default_limit_usd: 25,
      period: 'week',
      overrides: {},
    }),
  };
});

import { updateWorkspaceSpendLimits } from '~/api/workspaces';

describe('Wave P3 Admin Console API contracts', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('WorkspaceDetailDrawer sends valid backend spend limit periods (month|week) and numeric values', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <WorkspaceDetailDrawer
            workspace={{
              id: 'ws_demo',
              display_name: 'Demo',
              datasource_id: 'pg-main',
              llm_mode: 'hybrid',
              description: '',
              archived: false,
            }}
            datasources={['pg-main']}
            locale="en"
            onClose={() => {}}
          />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    // Wait for initial spendQuery data hydration before mutating form fields.
    await screen.findByDisplayValue('100');
    const periodSelect = screen.getByLabelText('Spend limit period') as HTMLSelectElement;
    const options = Array.from(periodSelect.options).map((o) => o.value);
    expect(options).toEqual(['month', 'week']);

    fireEvent.change(periodSelect, { target: { value: 'week' } });
    fireEvent.change(screen.getByLabelText('Shared limit USD'), { target: { value: '150' } });
    fireEvent.click(screen.getByRole('button', { name: /save spend limits/i }));

    await waitFor(() => {
      expect(updateWorkspaceSpendLimits).toHaveBeenCalledWith('ws_demo', {
        shared_limit_usd: 150,
        default_limit_usd: 25,
        period: 'week',
      });
    });
  });
});
