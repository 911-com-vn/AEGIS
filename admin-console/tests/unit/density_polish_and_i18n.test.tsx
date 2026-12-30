import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AppShell } from '~/components/AppShell';
import { StatusBar } from '~/components/StatusBar';
import AgentChat from '~/screens/AgentChat';
import Approvals from '~/screens/Approvals';
import Runs from '~/screens/Runs';
import Nodes from '~/screens/Nodes';
import FactoryDetail from '~/screens/FactoryDetail';
import { useAuthStore } from '~/api/client';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';
import * as systemApi from '~/api/system';
import * as searchInboxApi from '~/api/search_inbox';
import * as approvalsApi from '~/api/approvals';
import * as workspacesApi from '~/api/workspaces';
import * as factoriesApi from '~/api/factories';
import * as paperclipApi from '~/api/paperclip_waves';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');
vi.mock('~/api/system');
vi.mock('~/api/search_inbox');
vi.mock('~/api/approvals', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/approvals')>();
  return {
    ...actual,
    listApprovals: vi.fn(),
    getCurrentPrincipal: vi.fn(),
    listApprovalCards: vi.fn(),
  };
});
vi.mock('~/api/workspaces');
vi.mock('~/api/factories', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/factories')>();
  return {
    ...actual,
    getFactory: vi.fn(),
    listWorkItems: vi.fn(),
  };
});
vi.mock('~/api/paperclip_waves');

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

function renderShell() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/nodes']}>
        <Routes>
          <Route path="/admin" element={<AppShell />}>
            <Route path="nodes" element={<div>Nodes Page</div>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('PR 4 — density polish and EN/VI i18n', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    window.sessionStorage.clear();
    useAuthStore.getState().setToken('tok_test', 'admin@aegis.local');
    vi.mocked(runsApi.getAttention).mockResolvedValue({
      items: [],
      counts: { approvals: 0, failed_runs: 0, total: 0 },
    });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(systemApi.updatePresence).mockResolvedValue({ ok: true } as never);
    vi.mocked(searchInboxApi.searchWorkspace).mockResolvedValue({ query: '', items: [] });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('QuickOpenPalette in AppShell renders English under en (no Vietnamese leak) and Vietnamese under vi', async () => {
    // EN
    const { unmount } = renderShell();
    fireEvent.click(screen.getByRole('button', { name: /Quick open/i }));
    const enDialog = screen.getByRole('dialog', { name: 'Quick open' });
    const enInput = within(enDialog).getByPlaceholderText('Jump to screen… (Esc to close)');
    fireEvent.change(enInput, { target: { value: 'zzzz' } });

    expect(
      await within(enDialog).findByText('No matching factories or work items found.'),
    ).toBeInTheDocument();
    expect(within(enDialog).getByText('Workspace results (0)')).toBeInTheDocument();
    expect(enDialog.textContent).not.toMatch(/Đang tìm kiếm|Không tìm thấy|Kết quả Workspace/);
    unmount();

    // VI
    window.localStorage.setItem('aegis:locale', 'vi');
    renderShell();
    fireEvent.click(screen.getByRole('button', { name: /Mở nhanh/i }));
    const viDialog = screen.getByRole('dialog', { name: 'Mở nhanh' });
    const viInput = within(viDialog).getByPlaceholderText('Chuyển nhanh tới màn hình… (Esc để đóng)');
    fireEvent.change(viInput, { target: { value: 'zzzz' } });

    expect(
      await within(viDialog).findByText('Không tìm thấy factory hoặc work item phù hợp.'),
    ).toBeInTheDocument();
    expect(within(viDialog).getByText('Kết quả Workspace (0)')).toBeInTheDocument();
  });

  it('AgentChat renders consistent English copy (including Handed off) under en and Vietnamese copy (including Đã chuyển giao) under vi', async () => {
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
                title: 'Scope billing fix',
                created_by: 'usr_1',
                status: 'handed_off',
                linked_work_item_id: 'wi_42',
                created_at: '2026-12-28T05:00:00Z',
                updated_at: '2026-12-28T05:00:00Z',
              },
              {
                id: 'chat_2',
                workspace_id: 'ws_default',
                factory_id: 'fac_1',
                worker_name: 'foreman',
                title: 'Open thread',
                created_by: 'usr_1',
                status: 'open',
                created_at: '2026-12-28T05:01:00Z',
                updated_at: '2026-12-28T05:01:00Z',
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
              title: 'Scope billing fix',
              created_by: 'usr_1',
              status: 'handed_off',
              linked_work_item_id: 'wi_42',
              created_at: '2026-12-28T05:00:00Z',
              updated_at: '2026-12-28T05:00:00Z',
            },
            messages: [
              {
                id: 'cmsg_1',
                thread_id: 'chat_1',
                author_id: 'usr_1',
                author_kind: 'human',
                body: 'Scope done',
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

    // EN
    const { container: enContainer, unmount } = renderWithProviders(<AgentChat />);
    const handedOffEn = await screen.findByText('Handed off');
    expect(handedOffEn.className).toContain('whitespace-nowrap');
    expect(screen.getByRole('button', { name: 'Create thread' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Send' })).toBeInTheDocument();
    expect(enContainer.textContent).not.toContain('Đã chuyển giao');
    expect(enContainer.textContent).not.toContain('Tạo hội thoại');
    unmount();

    // VI
    window.localStorage.setItem('aegis:locale', 'vi');
    const { container: viContainer } = renderWithProviders(<AgentChat />);
    const handedOffVi = await screen.findByText('Đã chuyển giao');
    expect(handedOffVi.className).toContain('whitespace-nowrap');
    expect(screen.getByRole('button', { name: 'Tạo hội thoại' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Gửi' })).toBeInTheDocument();
    expect(viContainer.textContent).not.toContain('Handed off');
  });

  it('StatusBar renders localized needing attention copy and text-xs', () => {
    const { container, rerender } = render(
      <StatusBar attentionCount={3} route="/admin/runs" online locale="en" />,
    );
    const footer = container.querySelector('footer[data-slot="status-bar"]')!;
    expect(footer.className).toContain('text-xs');
    expect(footer.className).not.toContain('text-[11px]');
    expect(screen.getByText('3 needing attention')).toBeInTheDocument();

    rerender(<StatusBar attentionCount={3} route="/admin/runs" online locale="vi" />);
    expect(screen.getByText('3 mục cần chú ý')).toBeInTheDocument();
  });

  it('Approvals, Runs, Nodes, and FactoryDetail use text-xs instead of text-[10px]/text-[11px] and whitespace-nowrap on badges', async () => {
    // 1. Approvals
    vi.mocked(approvalsApi.listApprovals).mockResolvedValue({
      items: [
        {
          id: 'apr_1',
          workspace_id: 'ws_default',
          principal_id: 'agt_1',
          action: 'factory.deploy.production',
          risk_class: 'write.shared',
          state: 'pending',
          authority_chain: ['agt_1'],
          command_hash: 'abcdef123456',
          run_id: 'run_1',
          task_id: 'tsk_1',
          payload: {},
          created_at: new Date().toISOString(),
          expires_at: new Date(Date.now() + 5 * 60 * 1000).toISOString(),
        },
      ],
    });
    vi.mocked(approvalsApi.getCurrentPrincipal).mockResolvedValue({
      id: 'usr_admin',
      kind: 'human',
      flags: [],
      workspaces: ['ws_default'],
    });
    vi.mocked(approvalsApi.listApprovalCards).mockResolvedValue({
      cards: [
        {
          approval_id: 'apr_1',
          action: 'factory.deploy.production',
          summary: 'Deploy',
          state: 'open',
          updated_at: new Date().toISOString(),
        },
      ],
      storage: 'postgres',
    });
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({ items: [] });

    const { unmount: unmountApprovals } = renderWithProviders(<Approvals />);
    const expiringBadge = await screen.findByText('Expiring soon');
    expect(expiringBadge.className).toContain('text-xs');
    expect(expiringBadge.className).toContain('whitespace-nowrap');
    expect(expiringBadge.className).not.toContain('text-[10px]');

    const actionBadge = screen.getByText('factory.deploy.production');
    expect(actionBadge.className).toContain('whitespace-nowrap');
    const cardBadge = screen.getByText(/Card: open/);
    expect(cardBadge.className).toContain('whitespace-nowrap');
    const copyRow = screen.getByRole('button', { name: /Copy/i }).closest('div')!;
    expect(copyRow.className).toContain('text-xs');
    expect(copyRow.className).not.toContain('text-[11px]');
    unmountApprovals();

    // 2. Runs
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_1',
          workspace_id: 'ws_default',
          status: 'DONE',
          lane: 'fast',
          engine: 'claude',
          model: 'claude-sonnet-4-6',
          prompt_preview: 'Check density',
          created_at: '2026-12-25T10:00:00Z',
        },
      ],
    });
    const { unmount: unmountRuns } = renderWithProviders(<Runs />);
    const allTab = await screen.findByRole('button', { name: 'ALL' });
    expect(allTab.className).toContain('text-xs');
    expect(allTab.className).not.toContain('text-[11px]');
    const modelSub = screen.getByText('claude-sonnet-4-6');
    expect(modelSub.className).toContain('text-xs');
    expect(modelSub.className).not.toContain('text-[11px]');
    const runsTable = screen.getByRole('table');
    const laneBadge = within(runsTable).getByText('fast');
    expect(laneBadge.className).toContain('whitespace-nowrap');
    unmountRuns();

    // 3. Nodes
    vi.mocked(nodesApi.listNodes).mockResolvedValue({
      items: [
        {
          id: 'node_local_1',
          status: 'active',
          region: 'local',
          last_heartbeat_at: new Date().toISOString(),
          active_runs: 1,
          labels: ['engine:claude'],
          workspaces: ['ws_default'],
        },
      ],
    });
    vi.mocked(systemApi.getNodeMetrics).mockResolvedValue({ items: [] } as never);
    vi.mocked(paperclipApi.listNodeProbes).mockResolvedValue({ probes: [] });
    vi.mocked(nodesApi.listNodeRevocations).mockResolvedValue({
      crl: { configured: false, count: 0, serials: [] },
      items: [],
      storage: 'postgres',
    });

    const { unmount: unmountNodes } = renderWithProviders(<Nodes />);
    const localOnly = await screen.findByText('local-only');
    expect(localOnly.className).toContain('text-xs');
    expect(localOnly.className).toContain('whitespace-nowrap');
    expect(localOnly.className).not.toContain('text-[10px]');

    fireEvent.click(screen.getByRole('button', { name: 'Details' }));
    const drawer = await screen.findByLabelText('Node details for node_local_1');
    const lblBadge = within(drawer).getByText('engine:claude');
    const wsBadge = within(drawer).getByText('ws_default');
    expect(lblBadge.className).toContain('text-xs');
    expect(lblBadge.className).toContain('whitespace-nowrap');
    expect(wsBadge.className).toContain('text-xs');
    expect(wsBadge.className).toContain('whitespace-nowrap');
    unmountNodes();

    // 4. FactoryDetail
    vi.mocked(factoriesApi.getFactory).mockResolvedValue({
      id: 'fac_1',
      workspace_id: 'ws_default',
      name: 'Demo Factory',
      alias: 'demo-factory',
      source: 'managed',
      sync_mode: 'manual',
      active: { id: 'fdef_1', seq: 1, sha256: 'abc123' },
      created_by: 'usr_admin',
      created_at: '2026-12-25T00:00:00Z',
      updated_at: '2026-12-25T00:00:00Z',
    });
    vi.mocked(factoriesApi.listWorkItems).mockResolvedValue({ items: [] });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/factories/fac_1']}>
          <Routes>
            <Route path="/admin/factories/:id" element={<FactoryDetail />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => expect(screen.getByText('Demo Factory')).toBeInTheDocument());
    expect(screen.getByText('ws_default').className).toContain('whitespace-nowrap');
    expect(screen.getByText('Managed').className).toContain('whitespace-nowrap');
    expect(screen.getByText('seq #1 · fdef_1').className).toContain('whitespace-nowrap');

    const tabBadge = within(screen.getByRole('tab', { name: 'Công việc' })).getByText('Công việc');
    expect(tabBadge.className).toContain('text-xs');
    expect(tabBadge.className).toContain('whitespace-nowrap');
  });
});
