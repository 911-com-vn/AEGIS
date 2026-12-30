import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import RunDetail from '~/screens/RunDetail';
import AgentChat from '~/screens/AgentChat';
import Approvals from '~/screens/Approvals';
import Runs from '~/screens/Runs';
import Nodes from '~/screens/Nodes';
import * as runsApi from '~/api/runs';
import * as approvalsApi from '~/api/approvals';
import * as workspacesApi from '~/api/workspaces';
import * as nodesApi from '~/api/nodes';
import * as systemApi from '~/api/system';
import * as paperclipApi from '~/api/paperclip_waves';

vi.mock('~/api/runs');
vi.mock('~/api/approvals', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/approvals')>();
  return {
    ...actual,
    listApprovals: vi.fn(),
    getCurrentPrincipal: vi.fn(),
    listApprovalCards: vi.fn(),
    decideApproval: vi.fn(),
  };
});
vi.mock('~/api/workspaces');
vi.mock('~/api/nodes');
vi.mock('~/api/system');
vi.mock('~/api/paperclip_waves');
vi.mock('~/components/EventStream', () => ({
  EventStream: () => <div data-testid="event-stream-mock" />,
}));
vi.mock('~/components/FollowUpsPanel', () => ({
  FollowUpsPanel: () => <div data-testid="followups-mock" />,
}));

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('PR 3 — form labels and tabular-nums', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    window.sessionStorage.clear();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('RunDetail exposes accessible labels for steer and diff review inputs and tabular-nums on Started/Duration/Cost', async () => {
    vi.mocked(runsApi.getRun).mockResolvedValue({
      id: 'run_42',
      workspace_id: 'ws_default',
      status: 'DONE',
      lane: 'standard',
      prompt_preview: 'Verify labels',
      cost_usd: 0.125,
      duration_ms: 4200,
      created_at: '2026-12-25T10:00:00Z',
    });
    vi.mocked(runsApi.runStreamURL).mockReturnValue('/api/v1/runs/run_42/events');

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/runs/run_42']}>
          <Routes>
            <Route path="/admin/runs/:id" element={<RunDetail />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const startedLabel = await screen.findByText('Started:');
    expect(startedLabel.parentElement?.className).toContain('tabular-nums');
    expect(screen.getByText('Duration:').parentElement?.className).toContain('tabular-nums');
    expect(screen.getByText('Cost:').parentElement?.className).toContain('tabular-nums');

    expect(screen.getByLabelText('Steer active ACP run')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Diff note' }));
    expect(screen.getByLabelText('Diff file path')).toBeInTheDocument();
    expect(screen.getByLabelText('Diff line number')).toBeInTheDocument();
    expect(screen.getByLabelText('Diff review comment')).toBeInTheDocument();
  });

  it('AgentChat exposes accessible labels for new thread title, worker, composer textarea, and uses bg-primary text-primary-foreground on human bubbles', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith('/factories') || url.includes('/factories?')) {
        return new Response(
          JSON.stringify({
            items: [{ id: 'fac_1', workspace_id: 'ws_default', name: 'Demo Factory', alias: 'demo' }],
          }),
          { status: 200 },
        );
      }
      if (url.includes('/factories/fac_1/chats')) {
        return new Response(
          JSON.stringify({
            threads: [
              {
                id: 'chat_1',
                workspace_id: 'ws_default',
                factory_id: 'fac_1',
                worker_name: 'foreman',
                title: 'UI Audit Thread',
                created_by: 'usr_1',
                status: 'open',
                created_at: '2026-12-28T05:00:00Z',
                updated_at: '2026-12-28T05:00:00Z',
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.includes('/chats/chat_1/messages')) {
        return new Response(
          JSON.stringify({
            thread: {
              id: 'chat_1',
              workspace_id: 'ws_default',
              factory_id: 'fac_1',
              worker_name: 'foreman',
              title: 'UI Audit Thread',
              created_by: 'usr_1',
              status: 'open',
              created_at: '2026-12-28T05:00:00Z',
              updated_at: '2026-12-28T05:00:00Z',
            },
            messages: [
              {
                id: 'cmsg_1',
                thread_id: 'chat_1',
                author_id: 'usr_1',
                author_kind: 'human',
                body: 'Hello foreman',
                created_at: '2026-12-28T05:00:00Z',
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    renderWithProviders(<AgentChat />);

    const humanBody = await screen.findByText('Hello foreman');
    const bubble = humanBody.closest('div[class*="rounded-xl"]')!;
    expect(bubble.className).toContain('bg-primary');
    expect(bubble.className).toContain('text-primary-foreground');
    expect(bubble.className).not.toContain('bg-blue-600');

    expect(screen.getByLabelText('Tiêu đề hội thoại mới')).toBeInTheDocument();
    expect(screen.getByLabelText('Worker phụ trách')).toBeInTheDocument();
    const composer = screen.getByLabelText('Tin nhắn gửi Foreman / Worker');
    expect(composer.tagName).toBe('TEXTAREA');
  });

  it('Approvals Copy hash buttons have unique aria-labels containing approval ID in both en and vi', async () => {
    vi.mocked(approvalsApi.listApprovals).mockResolvedValue({
      items: [
        {
          id: 'apr_1',
          workspace_id: 'ws_default',
          principal_id: 'agt_1',
          action: 'shell.exec',
          risk_class: 'write.shared',
          state: 'pending',
          authority_chain: ['agt_1'],
          command_hash: 'deadbeef11223344',
          payload: {},
          created_at: '2026-12-28T05:00:00Z',
          expires_at: '2099-12-28T05:00:00Z',
        },
        {
          id: 'apr_2',
          workspace_id: 'ws_default',
          principal_id: 'agt_2',
          action: 'git.push',
          risk_class: 'egress',
          state: 'pending',
          authority_chain: ['agt_2'],
          command_hash: 'cafebabe55667788',
          payload: {},
          created_at: '2026-12-28T05:01:00Z',
          expires_at: '2099-12-28T05:01:00Z',
        },
      ],
    });
    vi.mocked(approvalsApi.getCurrentPrincipal).mockResolvedValue({
      id: 'usr_admin',
      kind: 'human',
      flags: [],
      workspaces: ['ws_default'],
    });
    vi.mocked(approvalsApi.listApprovalCards).mockResolvedValue({ cards: [], storage: 'postgres' });
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({ items: [] });

    // EN locale
    const { unmount } = renderWithProviders(<Approvals />);
    const copy1En = await screen.findByRole('button', { name: 'Copy Command hash apr_1' });
    const copy2En = screen.getByRole('button', { name: 'Copy Command hash apr_2' });
    expect(copy1En).not.toBe(copy2En);
    unmount();

    // VI locale
    window.localStorage.setItem('aegis:locale', 'vi');
    renderWithProviders(<Approvals />);
    const copy1Vi = await screen.findByRole('button', { name: 'Sao chép Mã băm lệnh apr_1' });
    const copy2Vi = screen.getByRole('button', { name: 'Sao chép Mã băm lệnh apr_2' });
    expect(copy1Vi).not.toBe(copy2Vi);
  });

  it('Runs and Nodes apply tabular-nums to Cost, Duration, Active runs, and CPU/RAM host metrics', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_tab_1',
          workspace_id: 'ws_default',
          status: 'DONE',
          lane: 'fast',
          prompt_preview: 'Run tabular check',
          cost_usd: 0.42,
          duration_ms: 15000,
          created_at: '2026-12-25T10:00:00Z',
        },
      ],
    });
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({ items: [] });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({
      items: [
        {
          id: 'node_1',
          status: 'active',
          region: 'local',
          last_heartbeat_at: new Date().toISOString(),
          active_runs: 3,
          models: [{ id: 'claude-3-7', name: 'Claude' }],
          labels: ['host'],
        },
      ],
    });
    vi.mocked(systemApi.getNodeMetrics).mockResolvedValue({
      items: [
        {
          node_id: 'node_1',
          cpu_pct: 37.5,
          ram_used_pct: 64.2,
          disk_free_bytes: 2 * 1024 * 1024 * 1024,
          recorded_at: new Date().toISOString(),
        },
      ],
    } as never);
    vi.mocked(paperclipApi.listNodeProbes).mockResolvedValue({ probes: [] });
    vi.mocked(nodesApi.listNodeRevocations).mockResolvedValue({
      crl: { configured: false, count: 0, serials: [] },
      items: [],
      storage: 'postgres',
    });

    // Runs table
    const { unmount: unmountRuns } = renderWithProviders(<Runs />);
    const costCell = (await screen.findByText('$0.420')).closest('td')!;
    const durCell = screen.getByText('15s').closest('td')!;
    expect(costCell.className).toContain('tabular-nums');
    expect(durCell.className).toContain('tabular-nums');
    unmountRuns();

    // Nodes table + details drawer host metrics
    renderWithProviders(<Nodes />);
    const table = await screen.findByRole('table');
    const row = table.querySelector('tbody tr')!;
    const activeRunsCell = row.querySelectorAll('td')[5];
    expect(activeRunsCell).toHaveTextContent('3');
    expect(activeRunsCell.className).toContain('tabular-nums');

    fireEvent.click(screen.getByRole('button', { name: 'Details' }));
    const cpuDd = (await screen.findByText('37.5%')).closest('dd')!;
    const ramDd = screen.getByText('64.2%').closest('dd')!;
    expect(cpuDd.className).toContain('tabular-nums');
    expect(ramDd.className).toContain('tabular-nums');
  });
});
