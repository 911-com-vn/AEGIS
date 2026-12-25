import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '~/api/client';
import * as factoriesApi from '~/api/factories';
import * as workspacesApi from '~/api/workspaces';
import Factories from '~/screens/Factories';

vi.mock('~/api/factories', async () => {
  const actual = await vi.importActual<typeof import('~/api/factories')>('~/api/factories');
  return {
    ...actual,
    listFactories: vi.fn(),
    createFactory: vi.fn(),
    syncFactoryDefinition: vi.fn(),
  };
});

vi.mock('~/api/workspaces', () => ({
  listWorkspaces: vi.fn(),
  registerWorkspace: vi.fn(),
}));

const renderFactories = () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/admin/factories']}>
        <Routes>
          <Route path="/admin/factories" element={<Factories />} />
          <Route path="/admin/factories/:id" element={<div>Factory Detail Page</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
};

describe('Factories screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(workspacesApi.listWorkspaces).mockResolvedValue({
      items: [
        { id: '*', display_name: 'All Workspaces', datasource_id: 'pg-main' },
        { id: 'ws_aegis', display_name: 'AEGIS Core', datasource_id: 'pg-main' },
        { id: 'ws_default', display_name: 'Default Workspace', datasource_id: 'pg-main' },
      ],
    });
  });

  it('renders factory list with alias, active snapshot, and links to detail/metrics/improvements', async () => {
    vi.mocked(factoriesApi.listFactories).mockResolvedValue({
      items: [
        {
          id: 'fac_1',
          workspace_id: 'ws_default',
          name: 'Nhà máy Chính',
          alias: 'nha-may-chinh',
          source: 'managed',
          sync_mode: 'manual',
          active: {
            definition_id: 'fdef_1',
            seq: 3,
            sha256: 'abcdef1234567890abcdef1234567890',
          },
          created_by: 'op@aegis.local',
          created_at: '2026-12-25T00:00:00Z',
          updated_at: '2026-12-25T00:00:00Z',
        },
        {
          id: 'fac_2',
          workspace_id: 'ws_aegis',
          name: 'Git Factory',
          alias: 'git-factory',
          source: 'git',
          sync_mode: 'on_merge',
          git: { repo: 'github.com:acme/demo-app', ref: 'main' },
          active: null,
          created_by: 'op@aegis.local',
          created_at: '2026-12-25T00:00:00Z',
          updated_at: '2026-12-25T00:00:00Z',
        },
      ],
    });

    renderFactories();

    await waitFor(() => expect(screen.getByText('Nhà máy Chính')).toBeInTheDocument());
    expect(screen.getByText('nha-may-chinh')).toBeInTheDocument();
    expect(screen.getByText('seq #3')).toBeInTheDocument();
    expect(screen.getByText('abcdef123456')).toBeInTheDocument();
    expect(screen.getByText('Chưa áp dụng')).toBeInTheDocument();

    const detailLinks = screen.getAllByRole('link', { name: 'Chi tiết' });
    expect(detailLinks[0]).toHaveAttribute('href', '/admin/factories/fac_1');
    expect(detailLinks[1]).toHaveAttribute('href', '/admin/factories/fac_2');

    const metricLinks = screen.getAllByRole('link', { name: 'Chỉ số' });
    expect(metricLinks[0]).toHaveAttribute('href', '/admin/factories/fac_1/metrics');

    const improvementLinks = screen.getAllByRole('link', { name: 'Cải tiến' });
    expect(improvementLinks[0]).toHaveAttribute('href', '/admin/factories/fac_1/improvements');
  });

  it('filters out "*" from workspace dropdowns and defaults create workspace to ws_default', async () => {
    vi.mocked(factoriesApi.listFactories).mockResolvedValue({ items: [] });

    renderFactories();

    const filterSelect = await screen.findByLabelText('Lọc theo workspace');
    await waitFor(() => {
      const filterOptions = within(filterSelect)
        .getAllByRole('option')
        .map((o) => (o as HTMLOptionElement).value);
      expect(filterOptions).not.toContain('*');
      expect(filterOptions).toEqual(['', 'ws_aegis', 'ws_default']);
    });

    fireEvent.change(filterSelect, { target: { value: 'ws_aegis' } });
    await waitFor(() =>
      expect(factoriesApi.listFactories).toHaveBeenCalledWith({ workspace_id: 'ws_aegis' }),
    );

    fireEvent.click(screen.getByRole('button', { name: '+ Tạo Nhà máy' }));

    const createSelect = (await screen.findByLabelText('Workspace')) as HTMLSelectElement;
    await waitFor(() => expect(createSelect.value).toBe('ws_default'));
    const createOptions = within(createSelect)
      .getAllByRole('option')
      .map((o) => (o as HTMLOptionElement).value);
    expect(createOptions).not.toContain('*');
    expect(createOptions).toEqual(['ws_aegis', 'ws_default']);
  });

  it('creates Managed factory with preloaded OFS v0.2.0 starter template and edited file content', async () => {
    vi.mocked(factoriesApi.listFactories).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.createFactory).mockResolvedValue({
      factory: {
        id: 'fac_new',
        workspace_id: 'ws_default',
        name: 'Nhà máy Alpha',
        alias: 'nha-may-alpha',
        source: 'managed',
        sync_mode: 'manual',
        created_by: 'op@aegis.local',
        created_at: '2026-12-25T00:00:00Z',
        updated_at: '2026-12-25T00:00:00Z',
      },
      active: {
        id: 'fdef_new',
        factory_id: 'fac_new',
        seq: 1,
        sha256: 'deadbeef0000',
        schema_version: '0.2.0',
        origin: 'managed',
        applied_by: 'op@aegis.local',
        applied_at: '2026-12-25T00:00:00Z',
      },
    });

    renderFactories();
    fireEvent.click(await screen.findByRole('button', { name: '+ Tạo Nhà máy' }));

    const wsSelect = (await screen.findByLabelText('Workspace')) as HTMLSelectElement;
    await waitFor(() => expect(wsSelect.value).toBe('ws_default'));

    fireEvent.change(screen.getByLabelText('Tên nhà máy'), {
      target: { value: 'Nhà máy Alpha' },
    });

    const aliasInput = screen.getByLabelText('Alias (định danh duy nhất)') as HTMLInputElement;
    expect(aliasInput.value).toBe('nha-may-alpha');

    // Starter files are loaded and editable
    const editor = screen.getByLabelText('Nội dung tệp định nghĩa') as HTMLTextAreaElement;
    expect(editor.value).toContain('schemaVersion: "0.2.0"');
    expect(editor.value).toContain('name: "Nhà máy Alpha"');

    fireEvent.change(editor, {
      target: { value: `${editor.value}\n# custom comment` },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Đăng ký & Áp dụng' }));

    await waitFor(() => expect(factoriesApi.createFactory).toHaveBeenCalledTimes(1));
    const callArg = vi.mocked(factoriesApi.createFactory).mock.calls[0][0];
    expect(callArg.workspace_id).toBe('ws_default');
    expect(callArg.name).toBe('Nhà máy Alpha');
    expect(callArg.alias).toBe('nha-may-alpha');
    expect(callArg.source).toBe('managed');
    expect(callArg.sync_mode).toBe('manual');
    expect(callArg.definition?.files.length).toBeGreaterThan(5);
    expect(
      callArg.definition?.files.find((f) => f.path === 'factory.yaml')?.content,
    ).toContain('# custom comment');
  });

  it('creates Git-backed factory without definition and triggers syncFactoryDefinition when checked', async () => {
    vi.mocked(factoriesApi.listFactories).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.createFactory).mockResolvedValue({
      factory: {
        id: 'fac_git_1',
        workspace_id: 'ws_default',
        name: 'Git Repo Factory',
        alias: 'git-repo-factory',
        source: 'git',
        sync_mode: 'on_merge',
        git: { repo: 'github.com:acme/demo-app', ref: 'release/v1', path: 'ops/factory' },
        created_by: 'op@aegis.local',
        created_at: '2026-12-25T00:00:00Z',
        updated_at: '2026-12-25T00:00:00Z',
      },
    });
    vi.mocked(factoriesApi.syncFactoryDefinition).mockResolvedValue({
      changed: true,
      commit: 'abc123',
      applied: true,
      definition_id: 'fdef_git_1',
      seq: 1,
      sha256: '123456abcdef',
    });

    renderFactories();
    fireEvent.click(await screen.findByRole('button', { name: '+ Tạo Nhà máy' }));
    const wsSelect = (await screen.findByLabelText('Workspace')) as HTMLSelectElement;
    await waitFor(() => expect(wsSelect.value).toBe('ws_default'));

    fireEvent.change(screen.getByLabelText('Tên nhà máy'), {
      target: { value: 'Git Repo Factory' },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Git-backed (Đồng bộ từ Git)' }));

    fireEvent.change(screen.getByLabelText('Kho Git (github.com:owner/repo)'), {
      target: { value: 'github.com:acme/demo-app' },
    });
    fireEvent.change(screen.getByLabelText('Chế độ đồng bộ'), {
      target: { value: 'on_merge' },
    });
    fireEvent.change(screen.getByLabelText('Nhánh / Ref'), {
      target: { value: 'release/v1' },
    });
    fireEvent.change(screen.getByLabelText('Thư mục con trong repo (tuỳ chọn)'), {
      target: { value: 'ops/factory' },
    });
    fireEvent.click(screen.getByLabelText('Đồng bộ định nghĩa Git ngay sau khi tạo'));

    fireEvent.click(screen.getByRole('button', { name: 'Đăng ký Nhà máy Git' }));

    await waitFor(() => expect(factoriesApi.createFactory).toHaveBeenCalledTimes(1));
    const payload = vi.mocked(factoriesApi.createFactory).mock.calls[0][0];
    expect(payload).toEqual({
      workspace_id: 'ws_default',
      name: 'Git Repo Factory',
      alias: 'git-repo-factory',
      source: 'git',
      sync_mode: 'on_merge',
      git: {
        repo: 'github.com:acme/demo-app',
        ref: 'release/v1',
        path: 'ops/factory',
      },
    });
    expect(payload.definition).toBeUndefined();

    await waitFor(() =>
      expect(factoriesApi.syncFactoryDefinition).toHaveBeenCalledWith('fac_git_1', {
        ref: 'release/v1',
      }),
    );
  });

  it('displays definition_invalid diagnostics with path:line:column in Vietnamese', async () => {
    vi.mocked(factoriesApi.listFactories).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.createFactory).mockRejectedValue(
      new ApiError(
        422,
        `422 Unprocessable Entity: ${JSON.stringify({
          error: 'definition_invalid',
          validation: {
            ok: false,
            diagnostics: [
              {
                severity: 'error',
                code: 'E0501_FOREMAN_REQUIRED',
                path: 'workers/foreman/worker.md',
                line: 3,
                column: 7,
                message: 'Exactly one foreman worker is required',
              },
              {
                severity: 'warning',
                code: 'W0100_DEPRECATED',
                path: 'factory.yaml',
                line: 10,
                col: 2,
                message: 'Legacy col fallback check',
              },
            ],
            truncated: false,
          },
        })}`,
      ),
    );

    renderFactories();
    fireEvent.click(await screen.findByRole('button', { name: '+ Tạo Nhà máy' }));
    const wsSelect = (await screen.findByLabelText('Workspace')) as HTMLSelectElement;
    await waitFor(() => expect(wsSelect.value).toBe('ws_default'));

    fireEvent.change(screen.getByLabelText('Tên nhà máy'), {
      target: { value: 'Broken Factory' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Đăng ký & Áp dụng' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Định nghĩa nhà máy không hợp lệ (definition_invalid)');
    expect(alert).toHaveTextContent(
      '[error] E0501_FOREMAN_REQUIRED tại workers/foreman/worker.md:3:7 — Exactly one foreman worker is required',
    );
    expect(alert).toHaveTextContent(
      '[warning] W0100_DEPRECATED tại factory.yaml:10:2 — Legacy col fallback check',
    );
  });
});
