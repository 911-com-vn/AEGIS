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
  close() {}
}

describe('Gate 2 regression: Runs `/` shortcut & RunDetail SSE edge cases', () => {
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

  it('ignores Ctrl+/, <input>, <textarea>, and contentEditable when pressing `/`', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        { id: 'run_1', workspace_id: 'ws_default', status: 'FAILED', lane: 'standard', prompt_preview: 'p', created_at: '2026-12-25T00:00:00Z' },
      ],
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/runs']}>
          <Routes>
            <Route path="/admin/runs" element={<Runs />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const filterInput = (await screen.findByLabelText('Filter runs')) as HTMLInputElement;

    // Ctrl+/ must not focus Filter runs
    (document.activeElement as HTMLElement | null)?.blur?.();
    fireEvent.keyDown(document.body, { key: '/', ctrlKey: true });
    expect(filterInput).not.toHaveFocus();

    // <input> focus must not steal focus
    const wsInput = screen.getByLabelText('Workspace') as HTMLInputElement;
    wsInput.focus();
    fireEvent.keyDown(wsInput, { key: '/' });
    expect(wsInput).toHaveFocus();

    // <div contenteditable="true"> must not steal focus (even in jsdom where isContentEditable is undefined)
    const ce = document.createElement('div');
    ce.setAttribute('contenteditable', 'true');
    ce.tabIndex = 0;
    document.body.appendChild(ce);
    ce.focus();
    fireEvent.keyDown(ce, { key: '/' });
    const focusedOnFilter = document.activeElement === filterInput;
    document.body.removeChild(ce);
    expect(focusedOnFilter).toBe(false);
  });

  it('cancels native beforeinput `/` and strips stray `/` even when filter already has text, while allowing `/api/v1` after keyup', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        { id: 'run_1', workspace_id: 'ws_default', status: 'FAILED', lane: 'standard', prompt_preview: '/api/v1', created_at: '2026-12-25T00:00:00Z' },
      ],
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/runs']}>
          <Routes>
            <Route path="/admin/runs" element={<Runs />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const filterInput = (await screen.findByLabelText('Filter runs')) as HTMLInputElement;

    // Pre-populate search filter, blur, then press `/`
    fireEvent.change(filterInput, { target: { value: 'abc' } });
    filterInput.blur();
    fireEvent.keyDown(document.body, { key: '/' });
    expect(filterInput).toHaveFocus();

    // Native beforeinput listener on the input element should cancel `/`
    const bi = new InputEvent('beforeinput', { data: '/', bubbles: true, cancelable: true });
    const cancelled = !filterInput.dispatchEvent(bi);
    expect(cancelled).toBe(true);

    // Even if stray `/` lands at start (cursor=0 -> "/abc"), it must not stick
    fireEvent.change(filterInput, { target: { value: '/abc' } });
    expect(filterInput.value).toBe('abc');

    // After keyup, typing `/api/v1` works normally
    fireEvent.keyUp(window, { key: '/' });
    fireEvent.change(filterInput, { target: { value: '/api/v1' } });
    expect(filterInput.value).toBe('/api/v1');
  });

  it('RunDetail handles ORPHANED without AgentCommandFailure and parses run.failed camelCase exitCode + diagnostic.category', async () => {
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_orph', workspace_id: 'ws_default', status: 'ORPHANED', lane: 'standard', prompt_preview: 'p', created_at: '2026-12-25T00:00:00Z',
    });
    const qc1 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const v1 = render(
      <QueryClientProvider client={qc1}>
        <MemoryRouter initialEntries={['/admin/runs/run_orph']}>
          <Routes>
            <Route path="/admin/runs/:id" element={<RunDetail />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(screen.getByText(/Status:/)).toBeInTheDocument());
    expect(document.querySelector('[data-slot="chat-recovery-banner"]')).toBeInTheDocument();
    expect(document.querySelector('[data-slot="agent-command-failure"]')).not.toBeInTheDocument();
    v1.unmount();

    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_f2', workspace_id: 'ws_default', status: 'FAILED', lane: 'standard', prompt_preview: 'p', created_at: '2026-12-25T00:00:00Z',
    });
    const qc2 = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc2}>
        <MemoryRouter initialEntries={['/admin/runs/run_f2']}>
          <Routes>
            <Route path="/admin/runs/:id" element={<RunDetail />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(document.querySelector('[data-slot="agent-command-failure"]')).toBeInTheDocument());
    const es = FakeEventSource.instances[FakeEventSource.instances.length - 1];
    act(() => {
      es.emit('run.failed', {
        seq: 1,
        type: 'run.failed',
        occurred_at: '2026-12-25T00:01:00Z',
        exitCode: 137,
        diagnostic: { category: 'OOM_KILL' },
        error: 'killed',
      });
    });
    const card = document.querySelector('[data-slot="agent-command-failure"]') as HTMLElement;
    expect(within(card).getByText(/OOM_KILL/)).toBeInTheDocument();
    expect(within(card).getByText(/exit_137/)).toBeInTheDocument();
    expect(within(card).getByText('killed')).toBeInTheDocument();
  });
});
