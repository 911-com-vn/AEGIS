import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import Runs from '~/screens/Runs';
import RunDetail from '~/screens/RunDetail';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  listeners = new Map<string, Array<(ev: MessageEvent) => void>>();
  onerror: (() => void) | null = null;
  constructor(public url: string) {
    FakeEventSource.instances.push(this);
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    const arr = this.listeners.get(type) ?? [];
    arr.push(fn);
    this.listeners.set(type, arr);
  }
  emit(type: string, data: unknown) {
    const ev = { type, data: JSON.stringify(data) } as MessageEvent;
    for (const fn of this.listeners.get(type) ?? []) fn(ev);
  }
  close() {
    // noop
  }
}

function renderRuns() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/runs']}>
        <Routes>
          <Route path="/admin/runs" element={<Runs />} />
          <Route path="/admin/runs/:id" element={<RunDetail />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function renderRunDetail(runId = 'run_1') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[`/admin/runs/${runId}`]}>
        <Routes>
          <Route path="/admin/runs/:id" element={<RunDetail />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Runs & RunDetail bugfixes (Bug 1 `/` focus & Bug 2 FAILED status)', () => {
  const origES = globalThis.EventSource;

  beforeEach(() => {
    vi.clearAllMocks();
    window.sessionStorage.clear();
    FakeEventSource.instances = [];
    vi.stubGlobal('EventSource', FakeEventSource as unknown as typeof EventSource);
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(runsApi.listFollowups).mockResolvedValue({ items: [] });
    vi.mocked(runsApi.runStreamURL).mockImplementation((id) => `/api/v1/runs/${id}/events`);
  });

  afterEach(() => {
    vi.stubGlobal('EventSource', origES);
  });

  it('Bug 1: `/` focuses Filter runs without inserting `/` into input value, while allowing typing `/` afterward and inside prompt', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_a',
          workspace_id: 'ws_default',
          status: 'FAILED',
          lane: 'standard',
          prompt_preview: 'Check /api/v1 routes',
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
    });

    renderRuns();
    const filterInput = (await screen.findByLabelText('Filter runs')) as HTMLInputElement;
    expect(screen.getByRole('button', { name: 'FAILED' })).toBeInTheDocument();

    // Ensure focus is on document.body and dispatch `/` keydown.
    (document.activeElement as HTMLElement | null)?.blur?.();
    fireEvent.keyDown(document.body, { key: '/' });
    expect(filterInput).toHaveFocus();

    // Simulate stray follow-on change event with `/` right after shortcut focus.
    fireEvent.change(filterInput, { target: { value: '/' } });
    expect(filterInput.value).toBe('');

    // Keyup clears the suppression guard, then typing `/api` works normally.
    fireEvent.keyUp(window, { key: '/' });
    fireEvent.change(filterInput, { target: { value: '/api' } });
    expect(filterInput.value).toBe('/api');

    // Pressing `/` inside Prompt textarea does NOT steal focus back to filterInput.
    const promptTextarea = screen.getByLabelText('Prompt') as HTMLTextAreaElement;
    promptTextarea.focus();
    fireEvent.keyDown(promptTextarea, { key: '/' });
    expect(promptTextarea).toHaveFocus();
  });

  it('Bug 2: RunDetail renders AgentCommandFailure for FAILED and ERROR, and omits for DONE', async () => {
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_failed',
      workspace_id: 'ws_default',
      status: 'FAILED',
      lane: 'standard',
      prompt_preview: 'broken',
      created_at: '2026-12-25T00:00:00Z',
    });

    const { unmount } = renderRunDetail('run_failed');
    await waitFor(() => {
      expect(document.querySelector('[data-slot="agent-command-failure"]')).toBeInTheDocument();
    });
    expect(screen.getByText(/Run terminated with FAILED status/)).toBeInTheDocument();

    // Emit SSE failed event and ensure exitCode, category, and stderrTail update.
    const es = FakeEventSource.instances[0];
    act(() => {
      es.emit('failed', {
        seq: 1,
        type: 'failed',
        occurred_at: '2026-12-25T00:01:00Z',
        exit_code: 2,
        diagnostic: { category: 'AUTH_EXPIRED' },
        error: 'token invalid',
      });
    });
    const failureCard = document.querySelector('[data-slot="agent-command-failure"]') as HTMLElement;
    expect(within(failureCard).getByText(/AUTH_EXPIRED/)).toBeInTheDocument();
    expect(within(failureCard).getByText(/exit_2/)).toBeInTheDocument();
    expect(within(failureCard).getByText('token invalid')).toBeInTheDocument();
    unmount();

    // ERROR status also renders AgentCommandFailure.
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_err',
      workspace_id: 'ws_default',
      status: 'ERROR',
      lane: 'standard',
      prompt_preview: 'err',
      created_at: '2026-12-25T00:00:00Z',
    });
    const viewErr = renderRunDetail('run_err');
    await waitFor(() => {
      expect(document.querySelector('[data-slot="agent-command-failure"]')).toBeInTheDocument();
    });
    viewErr.unmount();

    // DONE status must NOT render AgentCommandFailure.
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_done',
      workspace_id: 'ws_default',
      status: 'DONE',
      lane: 'standard',
      prompt_preview: 'ok',
      created_at: '2026-12-25T00:00:00Z',
    });
    renderRunDetail('run_done');
    await waitFor(() => {
      expect(screen.getByText(/Status:/)).toBeInTheDocument();
    });
    expect(document.querySelector('[data-slot="agent-command-failure"]')).not.toBeInTheDocument();
  });
});
