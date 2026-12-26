import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Runs from '~/screens/Runs';
import Automations from '~/screens/Automations';
import { OpsWatchPanel } from '~/components/OpsWatchPanel';
import { OperationsTab } from '~/components/factory/OperationsTab';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';
import * as workspacesApi from '~/api/workspaces';
import * as systemApi from '~/api/system';
import * as automationsApi from '~/api/automations';
import * as factoriesApi from '~/api/factories';
import * as clientApi from '~/api/client';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');
vi.mock('~/api/workspaces');
vi.mock('~/api/system');
vi.mock('~/api/automations');
vi.mock('~/api/factories');
vi.mock('~/screens/FactoryMetrics', () => ({ default: () => <div>metrics-stub</div> }));
vi.mock('~/screens/FactoryImprovements', () => ({ default: () => <div>improvements-stub</div> }));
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

describe('Option 3 + Option 2 UI wiring', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('Runs renders engine, model, node_id, cost_usd, and duration_ms columns', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({
      items: [
        {
          id: 'run_ops_99',
          workspace_id: 'ws_default',
          status: 'DONE',
          lane: 'slow',
          prompt_preview: 'Summarize PR #30',
          engine: 'deepseek',
          model: 'deepseek-chat',
          node_id: 'node_ds_01',
          cost_usd: 0.042,
          duration_ms: 12000,
          created_at: '2026-12-26T08:00:00Z',
        },
      ],
    });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({ items: [] });

    wrap(<Runs />);
    expect(await screen.findByText('deepseek-chat')).toBeInTheDocument();
    expect(screen.getByText('node_ds_01')).toBeInTheDocument();
    expect(screen.getByText('$0.042')).toBeInTheDocument();
    expect(screen.getByText('12s')).toBeInTheDocument();
  });

  it('OpsWatchPanel renders live human interventions from /system/interventions', async () => {
    vi.mocked(runsApi.listRuns).mockResolvedValue({ items: [] });
    vi.mocked(systemApi.getInterventions).mockResolvedValue({
      items: [{ workspace_id: 'ws_eng', lane: 'slow', kind: 'cancel', count: 3 }],
      total: 3,
      gathered_at: '2026-12-26T09:00:00Z',
    });

    wrap(<OpsWatchPanel />);
    expect(await screen.findByText('total: 3')).toBeInTheDocument();
    expect(screen.getByText('ws_eng')).toBeInTheDocument();
    expect(screen.getByText('cancel')).toBeInTheDocument();
  });

  it('Automations creates a db_change trigger automation with table_slug and ops', async () => {
    vi.mocked(automationsApi.listAutomations).mockResolvedValue({
      items: [
        {
          id: 'aut_db_1',
          workspace_id: 'ws_default',
          enabled: true,
          trigger: { kind: 'db_change', table_slug: 'orders', ops: ['insert', 'delete'] },
          template: { workspace_id: 'ws_default', principal_id: 'usr_1', prompt: 'Notify ops' },
        },
      ],
    });
    vi.mocked(automationsApi.createAutomation).mockResolvedValue({
      id: 'aut_db_2',
      workspace_id: 'ws_default',
      enabled: true,
      trigger: { kind: 'db_change', table_slug: 'leads', ops: ['insert'] },
      template: { workspace_id: 'ws_default', principal_id: 'usr_1', prompt: 'Triage lead' },
    });

    wrap(<Automations />);
    expect(await screen.findByText('orders [insert, delete]')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Prompt'), { target: { value: 'Triage lead' } });
    fireEvent.change(screen.getByLabelText('Trigger'), { target: { value: 'db_change' } });
    fireEvent.change(screen.getByLabelText('Table slug'), { target: { value: 'leads' } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'update' }));
    fireEvent.click(screen.getByRole('button', { name: /create/i }));

    await waitFor(() => {
      expect(automationsApi.createAutomation).toHaveBeenCalledWith(
        expect.objectContaining({
          prompt: 'Triage lead',
          trigger_kind: 'db_change',
          table_slug: 'leads',
          ops: ['insert'],
        }),
      );
    });
  });

  it('OperationsTab mounts ArtifactPreviewModal when clicking Sandbox Preview', async () => {
    vi.mocked(factoriesApi.listWorkItems).mockResolvedValue({ items: [], total: 0 });
    vi.mocked(factoriesApi.listFactoryArtifacts).mockResolvedValue({
      items: [
        {
          id: 'art_html_1',
          factory_id: 'fac_1',
          workspace_id: 'ws_default',
          work_item_id: 'wi_1',
          kind: 'report',
          title: 'HTML Report',
          mime_type: 'text/html',
          size_bytes: 512,
          created_by: 'usr_1',
          created_at: '2026-12-26T08:00:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.getWorkspaceSpendLimits).mockResolvedValue({
      workspace_id: 'ws_default',
      shared_limit_usd: 0,
      default_limit_usd: 0,
      period: 'month',
      overrides: {},
    } as never);
    vi.mocked(clientApi.apiFetch).mockResolvedValue({
      ticket: 'tkt_1',
      preview_url: '/preview/art_html_1?ticket=tkt_1',
      expires_at: '2026-12-26T10:00:00Z',
    });

    wrap(
      <OperationsTab
        factory={{
          id: 'fac_1',
          workspace_id: 'ws_default',
          name: 'Demo',
          slug: 'demo',
          created_by: 'usr_1',
          created_at: '2026-12-26T00:00:00Z',
          updated_at: '2026-12-26T00:00:00Z',
        } as never}
      />,
    );

    fireEvent.click(await screen.findByRole('button', { name: 'Sandbox Preview' }));
    expect(await screen.findByRole('dialog', { name: 'Artifact preview art_html_1' })).toBeInTheDocument();
    await waitFor(() => {
      expect(clientApi.apiFetch).toHaveBeenCalledWith(
        expect.stringContaining('/previews/art_html_1/ticket'),
        expect.objectContaining({ method: 'POST' }),
      );
    });
    const iframe = await screen.findByTitle('HTML Report');
    expect(iframe).toHaveAttribute('sandbox', 'allow-scripts allow-forms');
  });
});
