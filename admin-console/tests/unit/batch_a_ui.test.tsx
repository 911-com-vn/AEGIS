import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { SkillsLibraryPanel } from '~/components/SkillsLibraryPanel';
import { BranchClaimsPanel } from '~/components/BranchClaimsPanel';
import { PluginConsentPanel } from '~/components/PluginConsentPanel';
import { DefinitionTab } from '~/components/factory/DefinitionTab';
import { AutomationsTab } from '~/components/factory/AutomationsTab';
import * as opsExtras from '~/api/ops_extras';
import * as factoriesApi from '~/api/factories';

vi.mock('~/api/ops_extras');
vi.mock('~/api/factories', async () => {
  const actual = await vi.importActual<typeof import('~/api/factories')>('~/api/factories');
  return {
    ...actual,
    listFactoryDefinitions: vi.fn(),
    dryRunFactory: vi.fn(),
    listFactoryAutomations: vi.fn(),
    listFactoryIntegrations: vi.fn(),
    listIntegrationDeliveries: vi.fn(),
  };
});

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

const sampleFactory = {
  id: 'fac_1',
  workspace_id: 'ws_default',
  name: 'Demo Factory',
  alias: 'demo-factory',
  source: 'managed' as const,
  sync_mode: 'manual' as const,
  active: { definition_id: 'fdef_1', seq: 1, sha256: 'abc123' },
  created_by: 'usr_admin',
  created_at: '2026-12-26T00:00:00Z',
  updated_at: '2026-12-26T00:00:00Z',
};

describe('Batch A UI wiring', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('SkillsLibraryPanel lists, publishes, and installs skills', async () => {
    vi.mocked(opsExtras.listSkillLibrary).mockResolvedValue({
      storage: 'postgres',
      items: [{ skill_id: 'lint-fix', revision: 2, sha256: 'abcdef0123456789' }],
      installs: [],
    });
    vi.mocked(opsExtras.installSkill).mockResolvedValue({
      storage: 'postgres',
      install: { agent_id: 'agt_1', skill_id: 'lint-fix', revision: 2 },
    });

    wrap(<SkillsLibraryPanel />);
    expect(await screen.findByText('lint-fix')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Install target agent ID'), { target: { value: 'agt_1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Install' }));
    await waitFor(() => {
      expect(opsExtras.installSkill).toHaveBeenCalledWith('lint-fix', { agent_id: 'agt_1', revision: 2 });
    });
  });

  it('BranchClaimsPanel claims and releases branches', async () => {
    vi.mocked(opsExtras.listBranchClaims).mockResolvedValue({
      storage: 'postgres',
      items: [{ id: 'bc_1', repo: 'acme/app', branch: 'feat/a', owner_run_id: 'run_1' }],
    });
    vi.mocked(opsExtras.releaseBranchClaim).mockResolvedValue({ deleted: true });

    wrap(<BranchClaimsPanel />);
    expect(await screen.findByText('feat/a')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Release' }));
    await waitFor(() => {
      expect(opsExtras.releaseBranchClaim).toHaveBeenCalledWith('bc_1');
    });
  });

  it('PluginConsentPanel checks and grants consent', async () => {
    vi.mocked(opsExtras.checkPluginConsent).mockResolvedValue({ allowed: false });
    vi.mocked(opsExtras.grantPluginConsent).mockResolvedValue({ allowed: true });

    wrap(<PluginConsentPanel />);
    fireEvent.change(screen.getByLabelText('Plugin ID'), { target: { value: 'my-plugin' } });
    fireEvent.change(screen.getByLabelText('Plugin version'), { target: { value: '1.2.0' } });
    fireEvent.click(screen.getByRole('button', { name: 'Check' }));
    expect(await screen.findByText('not consented')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Grant consent' }));
    expect(await screen.findByText('allowed')).toBeInTheDocument();
  });

  it('DefinitionTab runs F16-Δ9 dry-run and renders plan stages', async () => {
    vi.mocked(factoriesApi.listFactoryDefinitions).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.dryRunFactory).mockResolvedValue({
      definition_id: 'fdef_1',
      plan: {
        start: [{ to: 'spec' }],
        stages: [{ path: 'spec', agent: { worker: 'architect', engine: 'claude' }, gates: ['human'] }],
        warnings: ['No online node matches gpu:a100'],
      },
    });

    wrap(<DefinitionTab factory={sampleFactory} />);
    fireEvent.click(screen.getByRole('button', { name: /Chạy thử \(Dry run\)/i }));
    expect(await screen.findByLabelText('Kết quả Dry run')).toBeInTheDocument();
    expect(screen.getByText(/No online node matches gpu:a100/i)).toBeInTheDocument();
    expect(screen.getByText('gate:human')).toBeInTheDocument();
  });

  it('AutomationsTab previews cron schedule via calendar-preview', async () => {
    vi.mocked(factoriesApi.listFactoryAutomations).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listFactoryIntegrations).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listIntegrationDeliveries).mockResolvedValue({ items: [] });
    vi.mocked(opsExtras.previewAutomationCalendar).mockResolvedValue({
      runs: ['2026-12-27T09:00:12Z', '2026-12-28T09:00:12Z'],
    });

    wrap(<AutomationsTab factory={sampleFactory} />);
    fireEvent.click(screen.getByRole('button', { name: 'Xem trước lịch' }));
    expect(await screen.findByText(/2026-12-27T09:00:12Z/)).toBeInTheDocument();
  });
});
