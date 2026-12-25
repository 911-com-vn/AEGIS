import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import * as factoriesApi from '~/api/factories';
import type { FactoryDetail } from '~/api/factories';
import { WorkItemsTab } from '~/components/factory/WorkItemsTab';
import { DefinitionTab } from '~/components/factory/DefinitionTab';
import { WorkersTab } from '~/components/factory/WorkersTab';

vi.mock('~/api/factories', async () => {
  const actual = await vi.importActual<typeof import('~/api/factories')>('~/api/factories');
  return {
    ...actual,
    listWorkItems: vi.fn(),
    createWorkItem: vi.fn(),
    getWorkItem: vi.fn(),
    listWorkItemEvents: vi.fn(),
    listWorkItemMessages: vi.fn(),
    sendWorkItemFollowup: vi.fn(),
    cancelWorkItem: vi.fn(),
    listFactoryDefinitions: vi.fn(),
    validateFactoryDefinition: vi.fn(),
    applyFactoryDefinition: vi.fn(),
    syncFactoryDefinition: vi.fn(),
    listFactoryWorkers: vi.fn(),
    validateWorkerImport: vi.fn(),
    getWorkerPersona: vi.fn(),
    updateWorkerPersona: vi.fn(),
  };
});

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

const managedFactory: FactoryDetail = {
  id: 'fac_1',
  workspace_id: 'ws_default',
  name: 'Nhà máy Demo',
  alias: 'nha-may-demo',
  source: 'managed',
  sync_mode: 'manual',
  active: {
    id: 'fdef_2',
    seq: 2,
    sha256: 'abc123def4567890',
    summary: {
      name: 'Nhà máy Demo',
      schemaVersion: '0.2.0',
      workers: [],
      blueprint: {
        worker: 'foreman',
        start: ['spec'],
        stages: ['spec', 'implement', 'review'],
      },
      scorers: [],
      automations: [],
      runners: ['linux'],
      benchmarkSuites: [],
      webhooks: [],
      routers: [],
    },
  },
  created_by: 'admin@aegis.local',
  created_at: '2026-12-25T00:00:00Z',
  updated_at: '2026-12-25T00:00:00Z',
};

const gitFactory: FactoryDetail = {
  ...managedFactory,
  id: 'fac_git',
  source: 'git',
  sync_mode: 'on_merge',
  git: { repo: 'github.com:acme/demo-app', ref: 'main' },
};

describe('WorkItemsTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('creates a work item, inspects detail/events/messages, sends follow-up, and cancels', async () => {
    vi.mocked(factoriesApi.listWorkItems).mockResolvedValue({
      items: [
        {
          id: 'wi_1',
          title: 'Sửa lỗi đăng nhập',
          state: 'awaiting_human',
          current_stage: 'review',
          source: 'api',
          definition_snapshot_id: 'fdef_2',
          created_at: '2026-12-25T01:00:00Z',
          updated_at: '2026-12-25T01:05:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.createWorkItem).mockResolvedValue({
      id: 'wi_new',
      factory_id: 'fac_1',
      workspace_id: 'ws_default',
      definition_snapshot_id: 'fdef_2',
      state: 'queued',
      current_stage: 'implement',
      source: 'api',
      budget_task_id: 'bt_1',
      budget_limit_tenths: 5000,
      created_at: '2026-12-25T02:00:00Z',
    });
    vi.mocked(factoriesApi.getWorkItem).mockResolvedValue({
      id: 'wi_1',
      factory_id: 'fac_1',
      workspace_id: 'ws_default',
      definition_snapshot_id: 'fdef_2',
      source: 'api',
      title: 'Sửa lỗi đăng nhập',
      body: 'Kiểm tra token hết hạn khi refresh.',
      state: 'awaiting_human',
      current_stage: 'review',
      state_version: 2,
      budget_task_id: 'bt_1',
      budget_limit_tenths: 7500,
      created_by: 'admin@aegis.local',
      created_at: '2026-12-25T01:00:00Z',
      updated_at: '2026-12-25T01:05:00Z',
      active_stage_run: {
        id: 'sr_1',
        work_item_id: 'wi_1',
        stage: 'review',
        kind: 'stage',
        worker: 'reviewer',
        attempt: 1,
        run_id: 'run_1',
        task_id: 'bt_1',
        lane: 'default',
        state: 'running',
        created_at: '2026-12-25T01:01:00Z',
      },
      open_gates: [
        {
          id: 'gate_1',
          work_item_id: 'wi_1',
          stage_run_id: 'sr_1',
          stage: 'review',
          gate: 'human-signoff',
          attempt: 1,
          decision: 'pending',
          prompt: 'Phê duyệt thay đổi',
          outputs: 'approved, changes_requested',
          opened_by: 'foreman',
          opened_at: '2026-12-25T01:04:00Z',
        },
      ],
      last_event_seq: 2,
    });
    vi.mocked(factoriesApi.listWorkItemEvents).mockResolvedValue({
      items: [
        {
          seq: 1,
          type: 'stage.transitioned',
          actor_type: 'worker',
          actor_id: 'foreman',
          occurred_at: '2026-12-25T01:02:00Z',
          payload: { to: 'review' },
          decision: {
            id: 'ev_1',
            work_item_id: 'wi_1',
            kind: 'route',
            method: 'llm',
            rationale: 'Đạt tiêu chí chuyển sang review',
            confidence: 0.92,
            inputs_sha256: 'deadbeef',
            worker: 'foreman',
            model: 'claude-sonnet-4-6',
            created_at: '2026-12-25T01:02:00Z',
          },
        },
      ],
      last_seq: 1,
    });
    vi.mocked(factoriesApi.listWorkItemMessages).mockResolvedValue({
      items: [
        {
          id: 42,
          work_item_id: 'wi_1',
          role: 'assistant',
          actor_type: 'worker',
          actor_id: 'foreman',
          message_kind: 'question',
          body: 'Vui lòng xác nhận cấu hình JWT.',
          created_at: '2026-12-25T01:03:00Z',
        },
      ],
      next_cursor: '',
    });
    vi.mocked(factoriesApi.sendWorkItemFollowup).mockResolvedValue({
      accepted: true,
      work_item_id: 'wi_1',
      state: 'running',
      message_id: 43,
      event_seq: 3,
    });
    vi.mocked(factoriesApi.cancelWorkItem).mockResolvedValue({
      id: 'wi_1',
      state: 'cancelled',
      runs_cancelled: ['sr_1'],
      gates_cancelled: ['gate_1'],
    });

    renderWithQuery(<WorkItemsTab factory={managedFactory} />);

    // Existing list renders
    await waitFor(() => expect(screen.getByText('Sửa lỗi đăng nhập')).toBeInTheDocument());

    // Filter triggers listWorkItems (state and source)
    fireEvent.change(screen.getByLabelText('Lọc theo trạng thái'), {
      target: { value: 'running' },
    });
    await waitFor(() =>
      expect(factoriesApi.listWorkItems).toHaveBeenCalledWith('fac_1', {
        state: 'running',
        source: undefined,
      }),
    );

    fireEvent.change(screen.getByLabelText('Lọc theo nguồn'), {
      target: { value: 'api' },
    });
    await waitFor(() =>
      expect(factoriesApi.listWorkItems).toHaveBeenCalledWith('fac_1', {
        state: 'running',
        source: 'api',
      }),
    );

    // Select existing work item to inspect details
    fireEvent.click(await screen.findByText('Sửa lỗi đăng nhập'));
    await waitFor(() =>
      expect(screen.getByText('Kiểm tra token hết hạn khi refresh.')).toBeInTheDocument(),
    );
    expect(screen.getByText('$7.50')).toBeInTheDocument();
    expect(screen.getByText('human-signoff', { exact: false })).toBeInTheDocument();
    expect(screen.getByText('Đạt tiêu chí chuyển sang review')).toBeInTheDocument();
    expect(screen.getByText('Vui lòng xác nhận cấu hình JWT.')).toBeInTheDocument();

    // Send follow-up replying to message #42
    fireEvent.click(screen.getByText('Trả lời #42'));
    fireEvent.change(screen.getByLabelText('Nội dung phản hồi'), {
      target: { value: 'Dùng thời hạn 15 phút.' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Gửi phản hồi' }));
    await waitFor(() =>
      expect(factoriesApi.sendWorkItemFollowup).toHaveBeenCalledWith('wi_1', {
        body: 'Dùng thời hạn 15 phút.',
        reply_to_message_id: '42',
        budget_usd: undefined,
      }),
    );

    // Cancel work item with ConfirmDialog
    fireEvent.change(screen.getByLabelText('Lý do hủy công việc (tùy chọn)'), {
      target: { value: 'Đổi hướng triển khai' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Hủy công việc' }));
    expect(screen.getByRole('alertdialog')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Xác nhận hủy' }));
    await waitFor(() =>
      expect(factoriesApi.cancelWorkItem).toHaveBeenCalledWith('wi_1', 'Đổi hướng triển khai'),
    );

    // Create a new work item using blueprint start_stage dropdown
    fireEvent.change(screen.getByLabelText('Tiêu đề công việc'), {
      target: { value: 'Thêm endpoint kiểm tra sức khỏe' },
    });
    fireEvent.change(screen.getByLabelText('Ngân sách (USD)'), {
      target: { value: '5' },
    });
    fireEvent.change(screen.getByLabelText('Nội dung / Yêu cầu chi tiết'), {
      target: { value: 'Trả về 200 OK kèm phiên bản.' },
    });
    fireEvent.change(screen.getByLabelText('Giai đoạn bắt đầu'), {
      target: { value: 'implement' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Tạo công việc' }));

    await waitFor(() =>
      expect(factoriesApi.createWorkItem).toHaveBeenCalledWith('fac_1', {
        title: 'Thêm endpoint kiểm tra sức khỏe',
        body: 'Trả về 200 OK kèm phiên bản.',
        budget_usd: 5,
        start_stage: 'implement',
      }),
    );
  });
});

describe('DefinitionTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists snapshots, loads starter template, validates with MaxErrors, applies, and rolls back', async () => {
    const onDefinitionChanged = vi.fn();
    vi.mocked(factoriesApi.listFactoryDefinitions).mockResolvedValue({
      items: [
        {
          id: 'fdef_2',
          factory_id: 'fac_1',
          seq: 2,
          sha256: 'sha2222222222222',
          schema_version: '0.2.0',
          origin: 'managed',
          applied_by: 'admin@aegis.local',
          applied_at: '2026-12-25T02:00:00Z',
          files: [
            {
              path: 'factory.yaml',
              sha256: 'f1',
              media_type: 'text/yaml',
              content: 'schemaVersion: "0.2.0"\nname: Snap 2',
            },
          ],
        },
        {
          id: 'fdef_1',
          factory_id: 'fac_1',
          seq: 1,
          sha256: 'sha1111111111111',
          schema_version: '0.2.0',
          origin: 'managed',
          applied_by: 'admin@aegis.local',
          applied_at: '2026-12-25T01:00:00Z',
          files: [
            {
              path: 'factory.yaml',
              sha256: 'f0',
              media_type: 'text/yaml',
              content: 'schemaVersion: "0.2.0"\nname: Snap 1',
            },
          ],
        },
      ],
    });
    vi.mocked(factoriesApi.validateFactoryDefinition).mockResolvedValue({
      ok: false,
      sha256: 'valsha123456',
      diagnostics: [
        {
          severity: 'error',
          code: 'E0101_MISSING_FIELD',
          path: 'factory.yaml',
          line: 3,
          column: 4,
          message: 'Thiếu trường bắt buộc.',
        },
      ],
      truncated: false,
    });
    vi.mocked(factoriesApi.applyFactoryDefinition).mockResolvedValue({
      definition_id: 'fdef_3',
      seq: 3,
      sha256: 'sha333',
      applied: true,
      active: true,
    });

    renderWithQuery(
      <DefinitionTab factory={managedFactory} onDefinitionChanged={onDefinitionChanged} />,
    );

    await waitFor(() => expect(screen.getByText('fdef_2')).toBeInTheDocument());
    expect(screen.getByText('Đang hoạt động')).toBeInTheDocument();

    // Sync Git button disabled on managed factory
    expect(screen.getByRole('button', { name: 'Đồng bộ Git' })).toBeDisabled();

    // Load minimal template
    fireEvent.click(screen.getByRole('button', { name: 'Nạp Template Tối giản' }));
    expect(screen.getByText('Cây tệp (2)')).toBeInTheDocument();

    // Validate sends options: { MaxErrors: 100 }
    fireEvent.click(screen.getByRole('button', { name: 'Kiểm tra' }));
    await waitFor(() =>
      expect(factoriesApi.validateFactoryDefinition).toHaveBeenCalledWith(
        'fac_1',
        expect.objectContaining({
          source: 'files',
          options: { MaxErrors: 100 },
        }),
      ),
    );
    expect(screen.getByText('E0101_MISSING_FIELD')).toBeInTheDocument();
    expect(screen.getByText('factory.yaml:3:4')).toBeInTheDocument();
    expect(screen.getByText('Thiếu trường bắt buộc.')).toBeInTheDocument();

    // Apply definition
    fireEvent.change(screen.getByLabelText('Ghi chú phiên bản áp dụng (tùy chọn)'), {
      target: { value: 'Áp dụng bản tối giản' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Áp dụng' }));
    await waitFor(() =>
      expect(factoriesApi.applyFactoryDefinition).toHaveBeenCalledWith(
        'fac_1',
        expect.objectContaining({
          source: 'managed',
          message: 'Áp dụng bản tối giản',
          expected_active_id: 'fdef_2',
        }),
      ),
    );
    expect(onDefinitionChanged).toHaveBeenCalled();

    // Rollback to snapshot #1
    const rollbackButtons = screen.getAllByRole('button', { name: 'Khôi phục' });
    fireEvent.click(rollbackButtons[1]);
    expect(screen.getByRole('alertdialog')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Xác nhận khôi phục' }));
    await waitFor(() =>
      expect(factoriesApi.applyFactoryDefinition).toHaveBeenCalledWith('fac_1', {
        source: 'rollback',
        rollback_to: 'fdef_1',
        message: 'Khôi phục về snapshot #1 (fdef_1)',
      }),
    );
  });

  it('syncs git definition when factory source is git', async () => {
    const onDefinitionChanged = vi.fn();
    vi.mocked(factoriesApi.listFactoryDefinitions).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.syncFactoryDefinition).mockResolvedValue({
      changed: true,
      commit: 'deadbeef1234',
      applied: true,
      definition_id: 'fdef_git_3',
      seq: 3,
      sha256: 'shagit',
    });

    renderWithQuery(
      <DefinitionTab factory={gitFactory} onDefinitionChanged={onDefinitionChanged} />,
    );

    const syncBtn = await screen.findByRole('button', { name: 'Đồng bộ Git' });
    expect(syncBtn).not.toBeDisabled();

    fireEvent.click(syncBtn);
    await waitFor(() =>
      expect(factoriesApi.syncFactoryDefinition).toHaveBeenCalledWith('fac_git', {
        ref: 'main',
        expected_active_id: 'fdef_2',
      }),
    );
    await waitFor(() => expect(screen.getByText('deadbeef1234')).toBeInTheDocument());
    expect(onDefinitionChanged).toHaveBeenCalled();
  });
});

describe('WorkersTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists workers, validates worker import spec, and loads/saves Persona', async () => {
    vi.mocked(factoriesApi.listFactoryWorkers).mockResolvedValue({
      factory_id: 'fac_1',
      definition_id: 'fdef_2',
      next_cursor: null,
      items: [
        {
          name: 'impl',
          workerRole: 'implement',
          description: 'Worker thực thi mã nguồn',
          engine: 'claude',
          model: 'claude-sonnet-4-6',
          profile: 'workspace_write',
          isolation: 'container',
          runner: 'linux',
          runnerLabels: ['gpu-none', 'linux-x64'],
          skills: [{ name: 'git-ops', scope: 'factory', sha256: 'abc' }],
          mcpServers: { github: { command: 'npx' } },
          source: { path: 'workers/impl/worker.md', sha256: 'xyz' },
        },
      ],
    });
    vi.mocked(factoriesApi.validateWorkerImport).mockResolvedValue({
      ok: true,
      source_path: 'workers/impl/worker.md',
    });
    vi.mocked(factoriesApi.getWorkerPersona).mockResolvedValue({
      worker_id: 'impl',
      soul: '# Soul\nCẩn trọng và kiểm thử kỹ.',
      memory: '# Memory\nƯu tiên pnpm test.',
    });
    vi.mocked(factoriesApi.updateWorkerPersona).mockResolvedValue({
      worker_id: 'impl',
      soul: '# Soul\nCập nhật mới.',
      memory: '# Memory\nƯu tiên pnpm test.',
      ok: true,
    });

    renderWithQuery(<WorkersTab factory={managedFactory} />);

    // Worker list renders all attributes
    await waitFor(() => expect(screen.getByText('impl')).toBeInTheDocument());
    expect(screen.getByText('implement')).toBeInTheDocument();
    expect(screen.getByText('claude')).toBeInTheDocument();
    expect(screen.getByText('claude-sonnet-4-6')).toBeInTheDocument();
    expect(screen.getByText('workspace_write')).toBeInTheDocument();
    expect(screen.getByText('container')).toBeInTheDocument();
    expect(screen.getByText('linux-x64')).toBeInTheDocument();
    expect(screen.getByText('git-ops (factory)')).toBeInTheDocument();
    expect(screen.getByText('MCP: github')).toBeInTheDocument();

    // Validate worker import spec (preloaded with DEFAULT_WORKER_IMPORT_SPEC)
    fireEvent.click(screen.getByRole('button', { name: 'Kiểm tra Import Spec' }));
    await waitFor(() =>
      expect(factoriesApi.validateWorkerImport).toHaveBeenCalledWith({
        source_path: 'workers/impl/worker.md',
        fields: ['name', 'workerRole', 'engine', 'model', 'profile'],
        custom_provider: undefined,
      }),
    );
    await waitFor(() => expect(screen.getByText('Hợp lệ')).toBeInTheDocument());

    // Open Persona drawer/panel
    fireEvent.click(screen.getByRole('button', { name: 'Chỉnh sửa Persona' }));
    await waitFor(() => expect(factoriesApi.getWorkerPersona).toHaveBeenCalledWith('impl'));
    expect(screen.getByText(/toàn cục theo tên worker/i)).toBeInTheDocument();

    const soulTextarea = await screen.findByLabelText('SOUL.md');
    expect(soulTextarea).toHaveValue('# Soul\nCẩn trọng và kiểm thử kỹ.');

    fireEvent.change(soulTextarea, { target: { value: '# Soul\nCập nhật mới.' } });
    fireEvent.click(screen.getByRole('button', { name: 'Lưu Persona' }));

    await waitFor(() =>
      expect(factoriesApi.updateWorkerPersona).toHaveBeenCalledWith('impl', {
        soul: '# Soul\nCập nhật mới.',
        memory: '# Memory\nƯu tiên pnpm test.',
      }),
    );
  });
});
