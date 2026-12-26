import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Runs from '~/screens/Runs';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';
import * as workspacesApi from '~/api/workspaces';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');
vi.mock('~/api/workspaces');

function wrap(initialEntries: string[] = ['/admin/runs']) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={initialEntries}>
        <Runs />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Runs screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_1',
          workspace_id: 'ws_default',
          status: 'QUEUED',
          lane: 'interactive',
          prompt_preview: 'Hello world',
          created_at: '2026-12-26T01:00:00Z',
        },
      ],
    });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({
      items: [
        { id: 'ws_default', display_name: 'Default', datasource_id: 'pg-main', archived: false },
        { id: 'ws_old', display_name: 'Old', datasource_id: 'pg-main', archived: true },
      ],
    });
  });

  it('includes PENDING/QUEUED tabs and warns when workspace is archived', async () => {
    wrap(['/admin/runs?workspace=ws_old']);
    expect(await screen.findByRole('button', { name: 'PENDING' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'QUEUED' })).toBeInTheDocument();
    expect(await screen.findByText(/workspace is archived/i)).toBeInTheDocument();
  });

  it('attaches engine:codex runner_labels when dispatching codex run', async () => {
    vi.mocked(runsApi.dispatchRun).mockResolvedValue({
      run_id: 'run_new',
      status: 'QUEUED',
    });

    wrap();
    fireEvent.change(screen.getByLabelText('Engine'), { target: { value: 'codex' } });
    fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Run codex check' } });
    fireEvent.change(screen.getByLabelText(/Extra runner labels/i), { target: { value: 'docker' } });
    fireEvent.click(screen.getByRole('button', { name: 'Dispatch run' }));

    await waitFor(() => {
      expect(runsApi.dispatchRun).toHaveBeenCalledWith(
        expect.objectContaining({
          engine: 'codex',
          runner_labels: ['engine:codex', 'docker'],
        }),
      );
    });
  });
});
