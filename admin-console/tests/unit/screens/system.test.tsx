import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import System from '~/screens/System';
import * as systemApi from '~/api/system';
import * as nodesApi from '~/api/nodes';
import * as approvalsApi from '~/api/approvals';

vi.mock('~/api/system');
vi.mock('~/api/nodes');
vi.mock('~/api/approvals');
vi.mock('~/components/AgentUsagePanel', () => ({ AgentUsagePanel: () => <div data-testid="agent-usage" /> }));
vi.mock('~/components/ServerVaultPanel', () => ({ ServerVaultPanel: () => <div data-testid="server-vault" /> }));
vi.mock('~/components/McpServersPanel', () => ({ McpServersPanel: () => <div data-testid="mcp-servers" /> }));
vi.mock('~/components/SkillsLibraryPanel', () => ({ SkillsLibraryPanel: () => <div data-testid="skills-library" /> }));
vi.mock('~/components/BranchClaimsPanel', () => ({ BranchClaimsPanel: () => <div data-testid="branch-claims" /> }));
vi.mock('~/components/PluginConsentPanel', () => ({ PluginConsentPanel: () => <div data-testid="plugin-consent" /> }));
vi.mock('~/components/OpsWatchPanel', () => ({ OpsWatchPanel: () => <div data-testid="ops-watch" /> }));
vi.mock('~/components/MemoryReviewPanel', () => ({ MemoryReviewPanel: () => <div data-testid="memory-review" /> }));

function wrap() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <System />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('System screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    vi.mocked(systemApi.getSystemCapabilities).mockResolvedValue({
      telemetry_enabled: false,
      media_max_file_bytes: 1024 * 1024,
      media_max_msg_bytes: 2 * 1024 * 1024,
      media_max_files: 4,
      pricing_models: 1,
      connectors: ['web'],
      busy_modes: ['queue'],
      ws_close_restart: 4001,
      drain_ingress_per_s: 10,
      tool_output_max: 16000,
      followup_wired: true,
      cards_wired: true,
      auto_policy_wired: true,
      mcp_access_wired: true,
      oauth_proxy_wired: true,
      webhook_hist_wired: true,
      ops_pg_wired: true,
    });
    vi.mocked(systemApi.getModelPricing).mockResolvedValue({ models: {}, background_defaults: {} });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(approvalsApi.getCurrentPrincipal).mockResolvedValue({
      id: 'usr_admin',
      kind: 'human',
      flags: ['agent.admin.console'],
      workspaces: ['ws_default'],
    });
    vi.mocked(systemApi.getDrainStatus).mockResolvedValue({
      phase: 'idle',
      draining: false,
      ingress_per_sec: 10,
      host_window_sec: 30,
      ws_close_code: 4001,
    });
    vi.mocked(systemApi.getOpsStatus).mockResolvedValue({
      ops_pg_wired: true,
      same_secret_ok: true,
      workflow_dag_acyclic: true,
      schema_check: { ok: false, current_version: 29, min_version: 30, missing_or_stale: ['0030'] },
    });
    vi.mocked(systemApi.getPresence).mockResolvedValue({
      items: [{ operator_id: 'usr_admin', state: 'away' }],
    });
    vi.mocked(systemApi.getRetentionPolicies).mockResolvedValue({ items: [] });
    vi.mocked(systemApi.getAgentNotificationLevel).mockResolvedValue({ agent_id: 'default', level: 'all' });
    vi.mocked(systemApi.setDrainState).mockResolvedValue({
      phase: 'draining',
      draining: true,
      ingress_per_sec: 10,
      host_window_sec: 30,
      ws_close_code: 4001,
    });
    vi.mocked(systemApi.getAuthJournal).mockResolvedValue({
      storage: 'postgres',
      items: [{ id: 1, event: 'login.ok', principal_id: 'usr_admin' }],
    });
  });

  it('syncs presence from server, shows schema mismatch details, and triggers drain with confirmation', async () => {
    wrap();
    expect(await screen.findByText(/mismatch \(v29 \/ min v30\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Missing\/stale: 0030/i)).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByLabelText('Operator presence state')).toHaveValue('away');
    });

    fireEvent.click(screen.getByRole('button', { name: 'Start drain' }));
    fireEvent.change(screen.getByLabelText(/Drain reason/i), { target: { value: 'deploy' } });
    const confirmBtns = screen.getAllByRole('button', { name: 'Start drain' });
    fireEvent.click(confirmBtns[confirmBtns.length - 1]);

    await waitFor(() => {
      expect(systemApi.setDrainState).toHaveBeenCalledWith(true, 'deploy');
    });
  });

  it('translates heading to VI and opens lazy Auth Journal panel', async () => {
    wrap();
    fireEvent.click(await screen.findByRole('button', { name: 'VI' }));
    expect(await screen.findByRole('heading', { name: /Hệ thống/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Auth Journal/i }));
    expect(await screen.findByText('login.ok')).toBeInTheDocument();
  });
});
