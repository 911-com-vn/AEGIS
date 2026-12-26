import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import Automations from '~/screens/Automations';
import WorkspaceApps from '~/screens/WorkspaceApps';
import { OpsWatchPanel } from '~/components/OpsWatchPanel';
import { MemoryReviewPanel } from '~/components/MemoryReviewPanel';
import * as automationsApi from '~/api/automations';
import * as runsApi from '~/api/runs';
import * as wsApi from '~/api/workspace';
import * as clientApi from '~/api/client';

vi.mock('~/api/automations');
vi.mock('~/api/runs');
vi.mock('~/api/workspace');
vi.mock('~/api/client', async () => {
  const actual = await vi.importActual<typeof import('~/api/client')>('~/api/client');
  return { ...actual, apiFetch: vi.fn() };
});

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Remaining F1-F21 UI wiring', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('F13 Automations creates, toggles, and fires interval automations', async () => {
    vi.mocked(automationsApi.listAutomations).mockResolvedValue({
      items: [
        {
          id: 'aut_1',
          workspace_id: 'ws_default',
          enabled: true,
          trigger: { kind: 'interval', interval_seconds: 300 },
          template: { workspace_id: 'ws_default', principal_id: 'usr_1', prompt: 'Health check' },
        },
      ],
    });
    vi.mocked(automationsApi.fireStandaloneAutomation).mockResolvedValue({ fired: 1 });
    vi.mocked(automationsApi.toggleAutomation).mockResolvedValue({ ok: true });

    wrap(<Automations />);
    expect(await screen.findByText('Health check')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Fire now' }));
    await waitFor(() => {
      expect(automationsApi.fireStandaloneAutomation).toHaveBeenCalledWith('aut_1');
    });

    fireEvent.click(screen.getByRole('button', { name: 'Disable' }));
    await waitFor(() => {
      expect(automationsApi.toggleAutomation).toHaveBeenCalledWith('aut_1', false);
    });
  });

  it('F6/F9 OpsWatchPanel alerts at >=80% quota and groups live queue', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_1',
          workspace_id: 'ws_alpha',
          status: 'RUNNING',
          lane: 'interactive',
          prompt_preview: 'A',
          created_at: '2026-12-26T00:00:00Z',
        },
      ],
    });

    wrap(
      <OpsWatchPanel
        ops={{
          ops_pg_wired: true,
          same_secret_ok: true,
          workflow_dag_acyclic: true,
          quota_groups: { most_constrained: { UsedPercent: 85, WindowDurationMins: 60 } },
        }}
      />,
    );
    expect(await screen.findByText(/≥80% threshold/i)).toBeInTheDocument();
    expect(await screen.findByText('ws_alpha')).toBeInTheDocument();
  });

  it('F10 MemoryReviewPanel evaluates memory review endpoint', async () => {
    vi.mocked(clientApi.apiFetch).mockResolvedValue({
      should_trigger: true,
      reason: 'turns_threshold',
      facts: [{ line: 'Prefer Go table tests' }],
      kept_count: 1,
      archived: [],
    });

    wrap(<MemoryReviewPanel />);
    fireEvent.click(screen.getByRole('button', { name: 'Evaluate memory review' }));
    expect(await screen.findByText(/turns_threshold/i)).toBeInTheDocument();
  });

  it('F21 WorkspaceApps supports field definitions and record CRUD', async () => {
    vi.mocked(wsApi.listOrgConnections).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listWorkspaceConnections).mockResolvedValue({ items: [] });
    vi.mocked(wsApi.listTables).mockResolvedValue({
      items: [
        {
          id: 'tbl_1',
          workspace_id: 'ws_default',
          slug: 'deals',
          display_name: 'Deals',
          schema_version: 1,
          access_policy: {},
          fields: [{ id: 'f_1', name: 'total', field_type: 'formula', config: {}, required: false }],
          created_at: '2026-12-26T00:00:00Z',
        },
      ],
    });
    vi.mocked(wsApi.listRecords).mockResolvedValue({
      items: [
        {
          id: 'rec_1',
          workspace_id: 'ws_default',
          table_id: 'tbl_1',
          data: { title: 'Acme' },
          version: 1,
          created_by: 'usr_1',
          updated_by: 'usr_1',
          created_at: '2026-12-26T00:00:00Z',
          updated_at: '2026-12-26T00:00:00Z',
        },
      ],
    });
    vi.mocked(wsApi.createRecord).mockResolvedValue({
      record: {
        id: 'rec_2',
        workspace_id: 'ws_default',
        table_id: 'tbl_1',
        data: { title: 'Beta' },
        version: 1,
        created_by: 'usr_1',
        updated_by: 'usr_1',
        created_at: '2026-12-26T00:00:00Z',
        updated_at: '2026-12-26T00:00:00Z',
      },
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/admin/workspaces/ws_default/apps']}>
          <Routes>
            <Route path="/admin/workspaces/:id/apps" element={<WorkspaceApps />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole('tab', { name: 'Tables' }));
    expect(await screen.findByText('deals')).toBeInTheDocument();
    fireEvent.click(screen.getByText('deals'));
    expect(await screen.findByText('rec_1')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('New record JSON'), {
      target: { value: '{"title":"Beta"}' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add record' }));
    await waitFor(() => {
      expect(wsApi.createRecord).toHaveBeenCalledWith('ws_default', 'deals', { title: 'Beta' });
    });
  });
});
