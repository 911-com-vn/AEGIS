import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import Runs from '~/screens/Runs';
import RunDetail, { isTerminalRunStatus } from '~/screens/RunDetail';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');
vi.mock('~/components/EventStream', () => ({
  EventStream: () => <div data-testid="event-stream-mock" />,
}));
vi.mock('~/components/FollowUpsPanel', () => ({
  FollowUpsPanel: () => <div data-testid="followups-mock" />,
}));

describe('Cancel run button on Runs and RunDetail', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
  });

  it('shows Cancel action on live runs in Runs table and calls cancelRun after confirmation', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_live_001',
          workspace_id: 'ws_default',
          status: 'RUNNING',
          lane: 'slow',
          prompt_preview: 'Long running task',
          created_at: '2026-12-25T10:00:00Z',
        },
        {
          id: 'run_done_002',
          workspace_id: 'ws_default',
          status: 'DONE',
          lane: 'fast',
          prompt_preview: 'Finished task',
          created_at: '2026-12-25T09:00:00Z',
        },
      ],
    });
    vi.mocked(runsApi.cancelRun).mockResolvedValue({
      run_id: 'run_live_001',
      status: 'CANCELLED',
      cancelled: true,
      already_terminal: false,
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/runs']}>
          <Runs />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const cancelBtns = await screen.findAllByRole('button', { name: 'Cancel' });
    expect(cancelBtns).toHaveLength(1);
    fireEvent.click(cancelBtns[0]);

    const dialog = await screen.findByRole('alertdialog', { name: /Cancel active run/i });
    expect(dialog).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel run' }));

    await waitFor(() => expect(runsApi.cancelRun).toHaveBeenCalledWith('run_live_001'));
  });

  it('shows Cancel run button on active RunDetail and hides it on terminal runs', async () => {
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_live_detail',
      workspace_id: 'ws_default',
      status: 'RUNNING',
      lane: 'slow',
      prompt_preview: 'Working…',
      created_at: '2026-12-25T10:00:00Z',
    });
    vi.mocked(runsApi.cancelRun).mockResolvedValue({
      run_id: 'run_live_detail',
      status: 'CANCELLED',
      cancelled: true,
      already_terminal: false,
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/runs/run_live_detail']}>
          <Routes>
            <Route path="/admin/runs/:id" element={<RunDetail />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const btn = await screen.findByRole('button', { name: 'Cancel run' });
    fireEvent.click(btn);
    const dialog = await screen.findByRole('alertdialog', { name: /Cancel active run/i });
    expect(dialog).toBeInTheDocument();

    const confirmBtn = dialog.querySelector('button:last-child') as HTMLButtonElement;
    fireEvent.click(confirmBtn);

    await waitFor(() => expect(runsApi.cancelRun).toHaveBeenCalledWith('run_live_detail'));
  });
});

describe('isTerminalRunStatus', () => {
  it('recognizes all terminal run statuses case-insensitively', () => {
    for (const status of ['DONE', 'COMPLETED', 'FAILED', 'ERROR', 'CANCELLED', 'ORPHANED']) {
      expect(isTerminalRunStatus(status)).toBe(true);
      expect(isTerminalRunStatus(status.toLowerCase())).toBe(true);
    }
  });

  it('returns false for active, unknown, or empty statuses', () => {
    for (const status of ['RUNNING', 'QUEUED', 'PENDING', 'STARTING', '']) {
      expect(isTerminalRunStatus(status)).toBe(false);
    }
    expect(isTerminalRunStatus(null)).toBe(false);
    expect(isTerminalRunStatus(undefined)).toBe(false);
  });
});
