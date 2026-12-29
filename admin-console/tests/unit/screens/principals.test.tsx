import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Principals from '~/screens/Principals';
import type { Principal } from '~/api/types';

const mockListPrincipals = vi.fn();
const mockCreatePrincipal = vi.fn();
const mockSuspend = vi.fn();
const mockUnsuspend = vi.fn();
const mockGrantFlag = vi.fn();
const mockRevokeFlag = vi.fn();
const mockListTokens = vi.fn();
const mockDelegateToken = vi.fn();
const mockRevokeToken = vi.fn();
const mockSwitchCheck = vi.fn();
const mockGetMe = vi.fn();
const mockGetAutoPolicy = vi.fn();
const mockSetAutoPolicy = vi.fn();
const mockListMcpServers = vi.fn();
const mockListMcpGrants = vi.fn();
const mockSetMcpGrant = vi.fn();

vi.mock('~/api/principals', () => ({
  listPrincipals: (...a: unknown[]) => mockListPrincipals(...a),
  createPrincipal: (...a: unknown[]) => mockCreatePrincipal(...a),
  suspendPrincipal: (...a: unknown[]) => mockSuspend(...a),
  unsuspendPrincipal: (...a: unknown[]) => mockUnsuspend(...a),
  grantFlag: (...a: unknown[]) => mockGrantFlag(...a),
  revokeFlag: (...a: unknown[]) => mockRevokeFlag(...a),
  listPrincipalTokens: (...a: unknown[]) => mockListTokens(...a),
  delegatePrincipalToken: (...a: unknown[]) => mockDelegateToken(...a),
  revokePrincipalToken: (...a: unknown[]) => mockRevokeToken(...a),
  checkAccountSwitch: (...a: unknown[]) => mockSwitchCheck(...a),
}));

vi.mock('~/api/approvals', async () => {
  const actual = await vi.importActual<typeof import('~/api/approvals')>('~/api/approvals');
  return {
    ...actual,
    getCurrentPrincipal: (...a: unknown[]) => mockGetMe(...a),
    getApprovalAutoPolicy: (...a: unknown[]) => mockGetAutoPolicy(...a),
    setApprovalAutoPolicy: (...a: unknown[]) => mockSetAutoPolicy(...a),
  };
});

vi.mock('~/components/ServiceAccountsPanel', () => ({ ServiceAccountsPanel: () => null }));

vi.mock('~/api/mcp', () => ({
  listMCPServers: (...a: unknown[]) => mockListMcpServers(...a),
  listMCPAgentGrants: (...a: unknown[]) => mockListMcpGrants(...a),
  setMCPAgentGrant: (...a: unknown[]) => mockSetMcpGrant(...a),
}));

function renderPrincipals() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <Principals />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const samplePrincipals: Principal[] = [
  {
    id: 'usr_admin',
    kind: 'human',
    display_name: 'Admin User',
    email: 'admin@aegis.local',
    dept_id: 'dpt_sec',
    workspaces: ['ws_default'],
    flags: ['agent.admin.console'],
    suspended: false,
  },
  {
    id: 'agt_ops_01',
    kind: 'agent',
    display_name: 'Ops Bot',
    dept_id: 'dpt_ops',
    workspaces: ['ws_ops'],
    flags: ['agent.profile.business_ops'],
    suspended: false,
  },
  {
    id: 'agt_locked',
    kind: 'agent',
    display_name: 'Locked Bot',
    workspaces: ['ws_ops'],
    flags: [],
    suspended: true,
    suspended_reason: 'incident #12',
  },
];

describe('Principals UI overhaul', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.setItem('aegis:locale', 'en');
    mockGetMe.mockResolvedValue({ id: 'usr_admin', kind: 'human', flags: ['agent.admin.console'], workspaces: ['ws_default'] });
    mockListPrincipals.mockResolvedValue({ items: samplePrincipals, storage: 'postgres' });
    mockListTokens.mockResolvedValue({ items: [], storage: 'postgres' });
    mockListMcpServers.mockResolvedValue({ servers: [{ name: 'codegraph', transport: 'stdio', enabled: true }] });
    mockListMcpGrants.mockResolvedValue({ items: [], storage: 'postgres' });
    mockGetAutoPolicy.mockResolvedValue({ agent_id: 'agt_ops_01', auto_approve: false, storage: 'postgres' });
  });

  it('shows empty state when no principals exist', async () => {
    mockListPrincipals.mockResolvedValue({ items: [], storage: 'postgres' });
    renderPrincipals();
    await screen.findByText(/No principals registered yet/i);
  });

  it('filters by kind/status, disables self-suspend, and warns on write_shared typo', async () => {
    renderPrincipals();
    await screen.findByText('usr_admin');
    expect(screen.getByText('postgres')).toBeInTheDocument();

    // Self-suspend button disabled
    const adminRow = screen.getByText('usr_admin').closest('tr')!;
    expect(within(adminRow).getByRole('button', { name: 'Suspend' })).toBeDisabled();

    // Typo warning on legacy underscore flag name
    const input = screen.getByLabelText('New flag for agt_ops_01');
    fireEvent.change(input, { target: { value: 'agent.approve.write_shared' } });
    await screen.findByText(/agent\.approve\.write\.shared/i);

    // Filter Suspended tab
    fireEvent.click(screen.getByRole('tab', { name: /Suspended/i }));
    expect(screen.getByText('agt_locked')).toBeInTheDocument();
    expect(screen.queryByText('agt_ops_01')).not.toBeInTheDocument();
  });

  it('requires reason to suspend and allows unsuspend', async () => {
    mockSuspend.mockResolvedValue({ ...samplePrincipals[1], suspended: true });
    mockUnsuspend.mockResolvedValue({ ...samplePrincipals[2], suspended: false });
    renderPrincipals();
    await screen.findByText('agt_ops_01');

    const opsRow = screen.getByText('agt_ops_01').closest('tr')!;
    fireEvent.click(within(opsRow).getByRole('button', { name: 'Suspend' }));

    const dialog = await screen.findByRole('alertdialog');
    const confirmBtn = within(dialog).getByRole('button', { name: 'Suspend' });
    expect(confirmBtn).toBeDisabled();

    fireEvent.change(within(dialog).getByLabelText('Suspend reason'), { target: { value: 'policy review' } });
    expect(confirmBtn).not.toBeDisabled();
    fireEvent.click(confirmBtn);

    await waitFor(() => expect(mockSuspend).toHaveBeenCalledWith('agt_ops_01', 'policy review'));

    const lockedRow = screen.getByText('agt_locked').closest('tr')!;
    fireEvent.click(within(lockedRow).getByRole('button', { name: 'Unsuspend' }));
    const uDialog = await screen.findByRole('alertdialog');
    fireEvent.click(within(uDialog).getByRole('button', { name: 'Unsuspend' }));
    await waitFor(() => expect(mockUnsuspend).toHaveBeenCalledWith('agt_locked', 'admin console unsuspend'));
  });

  it('creates a new principal via modal', async () => {
    mockCreatePrincipal.mockResolvedValue({
      id: 'agt_new_01', kind: 'agent', display_name: 'New Bot', flags: [], suspended: false,
    });
    renderPrincipals();
    await screen.findByText('usr_admin');

    fireEvent.click(screen.getByRole('button', { name: '+ New Principal' }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('Principal ID'), { target: { value: 'agt_new_01' } });
    fireEvent.change(within(dialog).getByLabelText('Display name'), { target: { value: 'New Bot' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create principal' }));

    await waitFor(() =>
      expect(mockCreatePrincipal).toHaveBeenCalledWith(
        expect.objectContaining({ id: 'agt_new_01', kind: 'agent', display_name: 'New Bot' }),
      ),
    );
  });

  it('opens detail drawer to toggle MCP access and issue a capability token', async () => {
    mockSetMcpGrant.mockResolvedValue({ allowed: false, storage: 'postgres' });
    mockDelegateToken.mockResolvedValue({
      record: {
        token_id: 'cap_test1',
        issuer_id: 'usr_admin',
        issuer_kind: 'human',
        workspace_id: 'ws_default',
        subject_id: 'agt_ops_01',
        subject_kind: 'agent',
        scope: ['runs:read', 'runs:dispatch'],
        risk_class: 'write.local',
        depth: 0,
        max_depth: 2,
        authority_chain: ['usr_admin', 'agt_ops_01'],
        expires_at: new Date(Date.now() + 3600_000).toISOString(),
        revoked: false,
        created_at: new Date().toISOString(),
      },
      token: 'jwt.one.time',
    });

    renderPrincipals();
    await screen.findByText('agt_ops_01');
    fireEvent.click(screen.getByRole('button', { name: 'agt_ops_01' }));

    const drawer = await screen.findByRole('dialog');
    await within(drawer).findByText('codegraph');
    fireEvent.click(within(drawer).getByRole('button', { name: 'Deny' }));
    await waitFor(() => expect(mockSetMcpGrant).toHaveBeenCalledWith('agt_ops_01', 'codegraph', false));

    fireEvent.click(within(drawer).getByRole('button', { name: 'Issue token' }));
    await within(drawer).findByText('jwt.one.time');
  });
});
