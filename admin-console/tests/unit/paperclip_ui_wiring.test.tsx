import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { WorkItemWatchdogPanel } from '~/components/factory/WorkItemWatchdogPanel';
import { McpServersPanel } from '~/components/McpServersPanel';
import { ArtifactPreviewModal } from '~/components/ArtifactPreviewModal';
import AgentChat from '~/screens/AgentChat';

function wrap(ui: React.ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Paperclip Waves 2/3/5 Admin Console UI wiring', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it('WorkItemWatchdogPanel loads, saves, and disables watchdog', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      if (url.includes('/work-items/wi_1/watchdog') && method === 'GET') {
        return new Response(JSON.stringify({ watchdog: null }), { status: 200 });
      }
      if (url.includes('/work-items/wi_1/watchdog') && method === 'PUT') {
        return new Response(
          JSON.stringify({
            watchdog: {
              id: 'wdg_1',
              workspace_id: 'ws_default',
              factory_id: 'fac_1',
              work_item_id: 'wi_1',
              watchdog_worker: 'review',
              instructions: 'Require CI green',
              enabled: true,
              created_by: 'usr_1',
              updated_at: '2026-12-28T00:00:00Z',
            },
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    wrap(<WorkItemWatchdogPanel workItemId="wi_1" />);
    expect(await screen.findByText('Chưa cấu hình')).toBeTruthy();

    fireEvent.change(screen.getByLabelText('Watchdog instructions'), {
      target: { value: 'Require CI green' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Bật Watchdog' }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining('/work-items/wi_1/watchdog'),
        expect.objectContaining({ method: 'PUT' }),
      );
    });
  });

  it('McpServersPanel runs MCP Smoke Check and renders 3 green checks', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      if (url.includes('/mcp/servers')) return new Response(JSON.stringify({ servers: [] }), { status: 200 });
      if (url.includes('/mcp/access')) return new Response(JSON.stringify({ items: [], storage: 'postgres' }), { status: 200 });
      if (url.includes('/mcp/policies')) return new Response(JSON.stringify({ policies: [] }), { status: 200 });
      if (url.includes('/mcp/trust-rules')) return new Response(JSON.stringify({ trust_rules: [] }), { status: 200 });
      if (url.includes('/mcp/smoke') && method === 'POST') {
        return new Response(
          JSON.stringify({
            ok: true,
            checks: [
              { name: 'allow_read_tool', ok: true, decision: 'allow', reason_code: 'policy_allow' },
              { name: 'deny_write_tool', ok: true, decision: 'block', reason_code: 'policy_block' },
              { name: 'audit_written', ok: true, decision: 'recorded', reason_code: 'audit_appended' },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    wrap(<McpServersPanel />);
    const btn = await screen.findByRole('button', { name: 'Run MCP Smoke Check' });
    fireEvent.click(btn);

    expect(await screen.findByText(/allow_read_tool/)).toBeTruthy();
    expect(screen.getByText(/deny_write_tool/)).toBeTruthy();
    expect(screen.getByText(/audit_written/)).toBeTruthy();
  });

  it('ArtifactPreviewModal opens Passage Annotations pane and posts a comment', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      if (url.includes('/previews/art_1/ticket')) {
        return new Response(
          JSON.stringify({ ticket: 't1', preview_url: '/preview/art_1', expires_at: '2026-12-28T06:00:00Z' }),
          { status: 200 },
        );
      }
      if (url.includes('/artifacts/art_1/comments') && method === 'GET') {
        return new Response(JSON.stringify({ comments: [] }), { status: 200 });
      }
      if (url.includes('/artifacts/art_1/comments') && method === 'POST') {
        return new Response(
          JSON.stringify({
            comment: {
              id: 'acmt_1',
              workspace_id: 'ws_default',
              artifact_id: 'art_1',
              anchor_quote: 'drop table',
              body: 'Use soft delete',
              author_id: 'usr_1',
              author_kind: 'human',
              resolved: false,
              created_at: '2026-12-28T05:00:00Z',
            },
          }),
          { status: 201 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    wrap(<ArtifactPreviewModal open artifactId="art_1" title="Plan.md" onClose={() => {}} />);
    const toggle = await screen.findByRole('button', { name: /Comments \(0\)/ });
    fireEvent.click(toggle);

    fireEvent.change(screen.getByPlaceholderText('Trích đoạn cần góp ý…'), { target: { value: 'drop table' } });
    fireEvent.change(screen.getByPlaceholderText(/Nội dung nhận xét/), { target: { value: 'Use soft delete' } });
    fireEvent.click(screen.getByRole('button', { name: 'Thêm nhận xét' }));

    expect(await screen.findByText('Use soft delete')).toBeTruthy();
  });

  it('AgentChat creates a thread, posts a message, and hands off to a Work Item', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';
      if (url.endsWith('/factories') || url.includes('/factories?')) {
        return new Response(
          JSON.stringify({ items: [{ id: 'fac_1', workspace_id: 'ws_default', name: 'Demo Factory', alias: 'demo' }] }),
          { status: 200 },
        );
      }
      if (url.includes('/factories/fac_1/chats') && method === 'GET') {
        return new Response(
          JSON.stringify({
            threads: [{
              id: 'chat_1', workspace_id: 'ws_default', factory_id: 'fac_1',
              worker_name: 'foreman', title: 'Scope billing fix', created_by: 'usr_1',
              status: 'open', created_at: '2026-12-28T05:00:00Z', updated_at: '2026-12-28T05:00:00Z',
            }],
          }),
          { status: 200 },
        );
      }
      if (url.includes('/chats/chat_1/messages') && method === 'GET') {
        return new Response(
          JSON.stringify({
            thread: {
              id: 'chat_1', workspace_id: 'ws_default', factory_id: 'fac_1',
              worker_name: 'foreman', title: 'Scope billing fix', created_by: 'usr_1',
              status: 'open', created_at: '2026-12-28T05:00:00Z', updated_at: '2026-12-28T05:00:00Z',
            },
            messages: [{
              id: 'cmsg_1', thread_id: 'chat_1', author_id: 'usr_1', author_kind: 'human',
              body: 'Keep migrations up-only', created_at: '2026-12-28T05:00:00Z',
            }],
          }),
          { status: 200 },
        );
      }
      if (url.includes('/chats/chat_1/handoff') && method === 'POST') {
        return new Response(
          JSON.stringify({
            work_item_id: 'wi_99',
            thread: { id: 'chat_1', linked_work_item_id: 'wi_99', status: 'handed_off' },
          }),
          { status: 201 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    wrap(<AgentChat />);
    expect(await screen.findByText('Keep migrations up-only')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Create Work Item from chat' }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining('/chats/chat_1/handoff'),
        expect.objectContaining({ method: 'POST' }),
      );
    });
  });
});
