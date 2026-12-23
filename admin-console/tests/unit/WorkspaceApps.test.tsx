import { describe, it, expect, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import WorkspaceApps from '~/screens/WorkspaceApps';
import * as wsApi from '~/api/workspace';

vi.mock('~/api/workspace');

const renderApps = () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/workspaces/ws_alpha/apps']}>
        <Routes>
          <Route path="/admin/workspaces/:id/apps" element={<WorkspaceApps />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
};

const finding = {
  id: 'sfind_1', scan_id: 'sscan_1', workspace_id: 'ws_alpha',
  severity: 'high', rule_id: 'R34', title: 'unsafe eval',
  description: 'eval() found', status: 'open', updated_at: '2026-12-23T00:00:00Z',
};

describe('WorkspaceApps screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(wsApi.listOrgConnections).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listWorkspaceConnections).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listTables).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listRecords).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listSnapshots).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listWebhooks).mockResolvedValue({ items: [] });
  });

  it('runs a scan and enforces an ignore reason before calling the API', async () => {
    vi.mocked(wsApi.createScan).mockResolvedValue({
      scan: { id: 'sscan_1', workspace_id: 'ws_alpha', status: 'queued', counts: {},
        started_by: 'usr_1', created_at: '2026-12-23T00:00:00Z' },
    });
    vi.mocked(wsApi.getScan).mockResolvedValue({
      scan: { id: 'sscan_1', workspace_id: 'ws_alpha', status: 'completed', counts: { high: 1 },
        started_by: 'usr_1', created_at: '2026-12-23T00:00:00Z' },
      findings: [finding],
    });
    vi.mocked(wsApi.fixFinding).mockResolvedValue({
      finding: { ...finding, status: 'fixing', fix_work_item_id: 'wi_1' },
    });
    vi.mocked(wsApi.ignoreFinding).mockResolvedValue({
      finding: { ...finding, status: 'ignored', ignore_reason: 'accepted risk' },
    });

    renderApps();
    fireEvent.click(screen.getByRole('tab', { name: 'Security Scans' }));
    fireEvent.click(screen.getByRole('button', { name: 'Scan workspace' }));
    await waitFor(() => expect(wsApi.createScan).toHaveBeenCalledWith('ws_alpha'));
    await waitFor(() => expect(screen.getByText(/unsafe eval/)).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Fix' }));
    await waitFor(() => expect(wsApi.fixFinding).toHaveBeenCalledWith('ws_alpha', 'sfind_1'));

    // Ignore without a reason must not call the API.
    fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
    expect(wsApi.ignoreFinding).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('reason_required');

    fireEvent.change(screen.getByLabelText('Ignore reason for sfind_1'), {
      target: { value: 'accepted risk' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
    await waitFor(() => expect(wsApi.ignoreFinding).toHaveBeenCalledWith('ws_alpha', 'sfind_1', 'accepted risk'));
  });

  it('caps test sample at 5 records and displays SSRF errors on webhooks', async () => {
    vi.mocked(wsApi.listTables).mockResolvedValue({
      items: [{
        id: 'wtbl_1', workspace_id: 'ws_alpha', slug: 'contacts', display_name: 'Contacts',
        schema_version: 1, access_policy: {}, created_at: '2026-12-23T00:00:00Z',
        fields: [{ id: 'wfld_ai', name: 'summary', field_type: 'ai_autofill', config: {}, required: false }],
      }],
    });
    vi.mocked(wsApi.listRecords).mockResolvedValue({
      items: ['1', '2', '3', '4', '5', '6'].map((n) => ({
        id: `wrec_${n}`, workspace_id: 'ws_alpha', table_id: 'wtbl_1',
        data: {}, version: 1, created_by: 'usr_1', updated_by: 'usr_1',
        created_at: '2026-12-23T00:00:00Z', updated_at: '2026-12-23T00:00:00Z',
      })),
    });
    vi.mocked(wsApi.testSample).mockResolvedValue({
      field_id: 'wfld_ai', evaluated: 5, samples: [{ summary: 'ok' }],
    });
    vi.mocked(wsApi.createWebhook).mockRejectedValue(new Error('422: ssrf_blocked'));

    renderApps();
    fireEvent.click(screen.getByRole('tab', { name: 'Tables' }));
    fireEvent.click(await screen.findByText('contacts'));
    await screen.findByText('6 records');
    fireEvent.click(screen.getByRole('button', { name: 'Run test sample' }));
    await waitFor(() => expect(wsApi.testSample).toHaveBeenCalledWith('ws_alpha', 'wfld_ai',
      ['wrec_1', 'wrec_2', 'wrec_3', 'wrec_4', 'wrec_5']));
    await waitFor(() => expect(screen.getByText('wfld_ai: 5 sample records')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: 'Webhooks' }));
    fireEvent.change(screen.getByLabelText('Target URL'), { target: { value: 'http://127.0.0.1/hook' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add webhook' }));
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('ssrf_blocked'));
  });
});
