import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import Workspaces from '~/screens/Workspaces';
import { slugifyWorkspaceId } from '~/lib/wave_p_ui';
import type { Workspace } from '~/api/types';

const mockListWorkspaces = vi.fn();
const mockRegister = vi.fn();
const mockUpdate = vi.fn();
const mockArchive = vi.fn();
const mockUnarchive = vi.fn();
const mockListLeases = vi.fn();
const mockGetSpend = vi.fn();
const mockPutSpend = vi.fn();
const mockListOrgConns = vi.fn();

vi.mock('~/api/workspaces', () => ({
  listWorkspaces: (...a: unknown[]) => mockListWorkspaces(...a),
  registerWorkspace: (...a: unknown[]) => mockRegister(...a),
  updateWorkspace: (...a: unknown[]) => mockUpdate(...a),
  archiveWorkspace: (...a: unknown[]) => mockArchive(...a),
  unarchiveWorkspace: (...a: unknown[]) => mockUnarchive(...a),
  listWorkspaceLeases: (...a: unknown[]) => mockListLeases(...a),
  getWorkspaceSpendLimits: (...a: unknown[]) => mockGetSpend(...a),
  updateWorkspaceSpendLimits: (...a: unknown[]) => mockPutSpend(...a),
}));

vi.mock('~/api/workspace', () => ({
  listOrgConnections: (...a: unknown[]) => mockListOrgConns(...a),
}));

function renderWorkspaces() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <Workspaces />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const sample: Workspace[] = [
  { id: 'ws_core', display_name: 'Core Platform', datasource_id: 'pg-main', llm_mode: 'sovereign', archived: false },
  { id: 'ws_old', display_name: 'Legacy WS', datasource_id: 'conn_1', llm_mode: 'cloud', archived: true },
];

describe('Workspaces UI overhaul', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.setItem('aegis:locale', 'en');
    mockListWorkspaces.mockResolvedValue({ items: sample, storage: 'postgres' });
    mockListOrgConns.mockResolvedValue({ items: [{ id: 'conn_1', display_name: 'Org PG' }] });
    mockListLeases.mockResolvedValue({ workspace_id: 'ws_core', items: [], source: 'live' });
    mockGetSpend.mockResolvedValue({ workspace_id: 'ws_core', shared_limit_usd: 100, default_limit_usd: 25, period: 'monthly' });
  });

  it('slugifies workspace IDs with underscores matching ^ws_[a-z0-9_]+$', () => {
    expect(slugifyWorkspaceId('Super App!')).toBe('ws_super_app');
    expect(slugifyWorkspaceId('  HR-Payroll 2026  ')).toBe('ws_hr_payroll_2026');
  });

  it('auto-generates ws_ ID and registers with explicit llm_mode', async () => {
    mockRegister.mockResolvedValue({
      id: 'ws_super_app', display_name: 'Super App', datasource_id: 'pg-main', llm_mode: 'sovereign', archived: false,
    });
    renderWorkspaces();
    await screen.findByText('ws_core');

    fireEvent.change(screen.getByLabelText('Display name'), { target: { value: 'Super App' } });
    expect(screen.getByLabelText(/Workspace ID/i)).toHaveValue('ws_super_app');

    fireEvent.change(screen.getByLabelText('LLM mode (§0.5)'), { target: { value: 'sovereign' } });
    fireEvent.click(screen.getByRole('button', { name: 'Register workspace' }));

    await waitFor(() =>
      expect(mockRegister).toHaveBeenCalledWith(
        expect.objectContaining({ id: 'ws_super_app', display_name: 'Super App', llm_mode: 'sovereign' }),
      ),
    );
  });

  it('filters active/archived and opens drawer for edit, archive, and spend limits', async () => {
    mockArchive.mockResolvedValue({ ...sample[0], archived: true });
    renderWorkspaces();
    await screen.findByText('ws_core');
    expect(screen.queryByText('ws_old')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('tab', { name: /Archived/i }));
    expect(screen.getByText('ws_old')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('tab', { name: /Active/i }));
    fireEvent.click(screen.getByRole('button', { name: 'ws_core' }));

    const drawer = await screen.findByRole('dialog');
    await within(drawer).findByText(/Active advisory leases/i);
    expect(await within(drawer).findByDisplayValue('100')).toBeInTheDocument();

    fireEvent.click(within(drawer).getByRole('button', { name: 'Archive' }));
    const confirm = await screen.findByRole('alertdialog');
    fireEvent.click(within(confirm).getByRole('button', { name: 'Archive' }));
    await waitFor(() => expect(mockArchive).toHaveBeenCalledWith('ws_core'));
  });
});
