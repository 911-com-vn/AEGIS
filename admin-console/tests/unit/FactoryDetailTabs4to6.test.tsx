import { describe, it, expect, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { ApiError } from '~/api/client';
import * as factoriesApi from '~/api/factories';
import * as metricsApi from '~/api/metrics';
import * as improvementsApi from '~/api/improvements';
import { EvalTab } from '~/components/factory/EvalTab';
import { AutomationsTab } from '~/components/factory/AutomationsTab';
import { OperationsTab } from '~/components/factory/OperationsTab';

vi.mock('~/api/factories', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/factories')>();
  return {
    ...actual,
    listFactoryScorers: vi.fn(),
    listScorerResults: vi.fn(),
    recordManualScorerResult: vi.fn(),
    listFactoryBenchmarks: vi.fn(),
    launchBenchmarkRun: vi.fn(),
    getBenchmarkRun: vi.fn(),
    cancelBenchmarkRun: vi.fn(),
    listRunBrokerTraces: vi.fn(),
    promoteBenchmarkTask: vi.fn(),
    listFactoryAutomations: vi.fn(),
    listFactoryIntegrations: vi.fn(),
    listIntegrationDeliveries: vi.fn(),
    publishAutomation: vi.fn(),
    fireAutomation: vi.fn(),
    listWorkItems: vi.fn(),
    listFactoryArtifacts: vi.fn(),
    uploadArtifactJson: vi.fn(),
    uploadArtifactMultipart: vi.fn(),
    fetchArtifactContent: vi.fn(),
    revokeArtifact: vi.fn(),
    purgeArtifact: vi.fn(),
    getWorkspaceSpendLimits: vi.fn(),
    updateWorkspaceSpendLimits: vi.fn(),
  };
});

vi.mock('~/api/metrics');
vi.mock('~/api/improvements');

const BASE_FACTORY: factoriesApi.FactoryDetail = {
  id: 'fac_1',
  workspace_id: 'ws_default',
  name: 'Nhà máy Demo',
  alias: 'demo-factory',
  source: 'managed',
  sync_mode: 'manual',
  git: { repo: 'github.com:acme/demo-app', ref: 'main' },
  active: { id: 'def_1', seq: 1, sha256: 'abc123' },
  created_by: 'usr_admin',
  created_at: '2026-12-25T00:00:00Z',
  updated_at: '2026-12-25T00:00:00Z',
};

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('EvalTab (Tab 4)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('shows Vietnamese guidance banner on 409 definition_not_active', async () => {
    vi.mocked(factoriesApi.listFactoryScorers).mockRejectedValue(
      new ApiError(409, '409 Conflict: {"error":"definition_not_active"}'),
    );
    vi.mocked(factoriesApi.listFactoryBenchmarks).mockRejectedValue(
      new ApiError(409, '409 Conflict: {"error":"definition_not_active"}'),
    );

    renderWithProviders(<EvalTab factory={BASE_FACTORY} />);

    await waitFor(() => {
      expect(screen.getByText('Chưa có định nghĩa đang hoạt động')).toBeInTheDocument();
    });
    expect(screen.getByText(/Định nghĩa/)).toBeInTheDocument();
  });

  it('lists scorers, submits manual score, launches/cancels benchmark, inspects broker traces, and promotes task', async () => {
    vi.mocked(factoriesApi.listFactoryScorers).mockResolvedValue({
      factory_id: 'fac_1',
      definition_snapshot_id: 'def_1',
      items: [
        {
          slug: 'quality',
          name: 'Code Quality',
          description: 'Chất lượng code',
          target: { kind: 'worker', workers: ['impl'], stages: [] },
          output: 'label',
          labels: [{ value: 'excellent', score: 0.95 }],
          passing_score: 0.6,
          sampling_rate: 50,
          rubric_sha256: 'sha',
          enabled: true,
          judge: { provider: 'anthropic', model: 'claude-sonnet-4-6', resolved: true },
          stats_24h: { scored: 10, succeeded: 9, unknown: 1, passed: 8, pass_rate: 0.8 },
        },
      ],
      next_cursor: null,
    });
    vi.mocked(factoriesApi.listScorerResults).mockResolvedValue({
      items: [
        {
          id: 'sr_1',
          factory_id: 'fac_1',
          scorer_slug: 'quality',
          target_kind: 'worker',
          run_id: 'run_1',
          work_item_id: 'wi_1',
          status: 'succeeded',
          classification: 'excellent',
          score: 0.95,
          passed: true,
          reasoning: 'Đạt chuẩn',
          judge: { provider: 'anthropic', model: 'claude-sonnet-4-6' },
          cost: { input_tokens: 100, output_tokens: 50, tenths: 1500 },
          trigger: 'auto',
          sampled: true,
          attempt: 1,
          is_current: true,
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
      next_cursor: null,
    });
    vi.mocked(factoriesApi.recordManualScorerResult).mockResolvedValue({
      scorer_result_id: 'sr_manual_1',
      status: 'queued',
    });

    vi.mocked(factoriesApi.listFactoryBenchmarks).mockResolvedValue({
      factory_id: 'fac_1',
      definition_snapshot_id: 'def_1',
      items: [
        {
          slug: 'regression',
          name: 'Regression Suite',
          target: { kind: 'worker', worker: 'impl' },
          task_count: 1,
          tasks: ['smoke-check'],
          configurations: ['baseline'],
          latest_run: { id: 'brun_running', suite_slug: 'regression', status: 'running', created_at: '2026-12-25T00:00:00Z' },
        },
      ],
      runs: [
        { id: 'brun_running', suite_slug: 'regression', status: 'running', created_at: '2026-12-25T00:00:00Z' },
      ],
      next_cursor: null,
    });

    vi.mocked(factoriesApi.getBenchmarkRun).mockResolvedValue({
      id: 'brun_running',
      suite: { slug: 'regression', name: 'Regression Suite' },
      status: 'running',
      definition_snapshot_id: 'def_1',
      params: {},
      counts: { completed: 1 },
      cost: { run_cost_tenths: 1000, judge_cost_tenths: 500, total_tenths: 1500 },
      configurations: [
        {
          name: 'baseline',
          trials: 1,
          correctness: { passed: 1, scored: 1, unknown: 0, pass_rate: 1, avg_score: 1 },
          scorers: {},
          cost: { total_tenths: 1000, avg_tenths_per_trial: 1000 },
          duration: { avg_ms: 1200 },
          per_task: [],
        },
      ],
      trials: [
        {
          id: 'trial_1',
          task_slug: 'smoke-check',
          configuration: 'baseline',
          repetition: 1,
          status: 'succeeded',
          run_id: 'run_trial_1',
          work_item_id: 'wi_trial_1',
          cost_tenths: 1000,
          judge_cost_tenths: 500,
          correctness_passed: true,
          scores: {},
        },
      ],
    });
    vi.mocked(factoriesApi.listRunBrokerTraces).mockResolvedValue({
      run_id: 'run_trial_1',
      workspace_id: 'ws_default',
      items: [
        {
          id: 'bt_1',
          workspace_id: 'ws_default',
          run_id: 'run_trial_1',
          target_host: 'api.github.com',
          method: 'GET',
          status_code: 200,
          duration_ms: 42,
          blocked: false,
          created_at: '2026-12-25T00:01:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.launchBenchmarkRun).mockResolvedValue({
      id: 'brun_new',
      suite_slug: 'regression',
      status: 'queued',
      trials_total: 1,
      params: {},
      budget_usd: 5,
      judge_budget_usd: 1,
      created_at: '2026-12-25T00:02:00Z',
    });
    vi.mocked(factoriesApi.cancelBenchmarkRun).mockResolvedValue({
      id: 'brun_running',
      status: 'cancelled',
    });
    vi.mocked(factoriesApi.promoteBenchmarkTask).mockResolvedValue({
      task_slug: 'new-task',
      yaml: 'title: "New Task"\nstartingRepoRefs:\n  - "github.com:acme/demo-app@1111111111111111111111111111111111111111"\n',
      starting_repo_refs: ['github.com:acme/demo-app@1111111111111111111111111111111111111111'],
      draft_success_criteria: 'Passes all unit tests',
    });

    renderWithProviders(<EvalTab factory={BASE_FACTORY} />);

    // Scorers + stats + results
    await waitFor(() => expect(screen.getByText('Code Quality')).toBeInTheDocument());
    expect(screen.getByText('80%')).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText('sr_1')).toBeInTheDocument());

    // Manual score submission
    fireEvent.change(screen.getByLabelText('Run ID (trạng thái terminal)'), {
      target: { value: 'run_99' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Ghi điểm thủ công' }));
    await waitFor(() => {
      expect(factoriesApi.recordManualScorerResult).toHaveBeenCalledWith('quality', {
        factory_id: 'fac_1',
        run_id: 'run_99',
      });
    });

    // Benchmark budget > 0 enforcement
    fireEvent.change(screen.getByLabelText(/Ngân sách USD/), { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: 'Chạy Benchmark' }));
    await waitFor(() => {
      expect(screen.getByText('Ngân sách (budget_usd) phải lớn hơn 0.')).toBeInTheDocument();
    });
    expect(factoriesApi.launchBenchmarkRun).not.toHaveBeenCalled();

    // Valid launch
    fireEvent.change(screen.getByLabelText(/Ngân sách USD/), { target: { value: '12.5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Chạy Benchmark' }));
    await waitFor(() => {
      expect(factoriesApi.launchBenchmarkRun).toHaveBeenCalledWith(
        'fac_1',
        'regression',
        expect.objectContaining({ budget_usd: 12.5, repetitions: 1, max_parallel: 1 }),
      );
    });

    // Cancel running run & Broker Traces
    fireEvent.click(screen.getByRole('button', { name: 'Hủy' }));
    await waitFor(() => {
      expect(factoriesApi.cancelBenchmarkRun).toHaveBeenCalledWith('brun_running');
    });

    await waitFor(() => expect(screen.getByText('run_trial_1')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Xem Broker Traces' }));
    await waitFor(() => {
      expect(factoriesApi.listRunBrokerTraces).toHaveBeenCalledWith('run_trial_1');
      expect(screen.getByText('api.github.com')).toBeInTheDocument();
    });

    // Promote task requires valid repo_ref
    fireEvent.change(screen.getByLabelText('Task Slug *'), { target: { value: 'new-task' } });
    fireEvent.change(screen.getByLabelText(/Repo Ref \*/), { target: { value: 'invalid-ref' } });
    fireEvent.click(screen.getByRole('button', { name: 'Promote Task' }));
    await waitFor(() => {
      expect(screen.getByText(/repo_ref phải khớp định dạng/)).toBeInTheDocument();
    });
    expect(factoriesApi.promoteBenchmarkTask).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Dùng gợi ý' }));
    fireEvent.click(screen.getByRole('button', { name: 'Promote Task' }));
    await waitFor(() => {
      expect(factoriesApi.promoteBenchmarkTask).toHaveBeenCalledWith(
        'fac_1',
        'regression',
        expect.objectContaining({
          task_slug: 'new-task',
          repo_ref: 'github.com:acme/demo-app@1111111111111111111111111111111111111111',
        }),
      );
      expect(screen.getByText(/YAML Task được tạo/)).toBeInTheDocument();
    });
  });
});

describe('AutomationsTab (Tab 5)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('lists automations, publishes unpublished, fires with valid delivery_key, and inspects deliveries payload', async () => {
    vi.mocked(factoriesApi.listFactoryAutomations).mockResolvedValue({
      items: [
        {
          automation_id: 'auto_unpub',
          name: 'nightly',
          display_name: 'Phân loại hằng đêm',
          trigger_index: 0,
          enabled: false,
          trigger_kind: 'cron',
          trigger_spec: { cron: '0 3 * * *' },
          target_worker: 'foreman',
          last_status: 'unpublished',
        },
        {
          automation_id: 'auto_live',
          name: 'pr-triage',
          display_name: 'Đánh giá PR',
          trigger_index: 0,
          enabled: true,
          trigger_kind: 'webhook',
          trigger_spec: { provider: 'github', event: 'pull_request' },
          target_worker: 'reviewer',
          target_stage: 'review',
          last_status: 'published',
          paused_connection: true,
        },
      ],
    });
    vi.mocked(factoriesApi.listFactoryIntegrations).mockResolvedValue({
      items: [
        {
          provider: 'github',
          configured: true,
          status: 'available',
          secret_configured: true,
          webhook_path: '/api/v1/webhooks/github',
          events: ['pull_request'],
          enabled_automations: 1,
          custom_webhooks: [
            {
              name: 'deploy-hook',
              auth_mode: 'hmac',
              signature_scheme: 'sha256',
              enabled: true,
              secret_configured: true,
              webhook_path: '/api/v1/webhooks/deploy-hook',
            },
          ],
        },
      ],
    });
    vi.mocked(factoriesApi.listIntegrationDeliveries).mockImplementation(async (_fid, params) => ({
      items: [
        {
          id: 'del_1',
          source: 'github',
          delivery_id: 'gh-123',
          event_kind: 'pull_request',
          signature_ok: true,
          received_at: '2026-12-25T00:00:00Z',
          processed: true,
          process_status: 'processed',
          work_item_id: 'wi_77',
          payload: params?.include_payload ? { action: 'opened', secret: '[REDACTED]' } : undefined,
        },
      ],
    }));
    vi.mocked(factoriesApi.publishAutomation).mockResolvedValue({
      published: true,
      automation_id: 'auto_unpub',
    });
    vi.mocked(factoriesApi.fireAutomation).mockResolvedValue({
      fired: 1,
      work_item_ids: ['wi_88'],
      mode: 'test',
      is_test: true,
      delivery_id: 'del_manual_1',
    });

    renderWithProviders(<AutomationsTab factory={BASE_FACTORY} />);

    await waitFor(() => expect(screen.getByText('Phân loại hằng đêm')).toBeInTheDocument());
    expect(screen.getByText('paused_connection')).toBeInTheDocument();
    expect(screen.getByText('deploy-hook')).toBeInTheDocument();

    // Publish unpublished automation
    fireEvent.click(screen.getByRole('button', { name: 'Xuất bản' }));
    await waitFor(() => {
      expect(factoriesApi.publishAutomation).toHaveBeenCalledWith('fac_1', 'auto_unpub');
    });

    // Fire enabled automation
    const fireButtons = screen.getAllByRole('button', { name: 'Kích hoạt' });
    fireEvent.click(fireButtons[1]);

    const dialog = screen.getByRole('dialog');
    const deliveryInput = within(dialog).getByLabelText('Delivery Key *') as HTMLInputElement;
    expect(deliveryInput.value).toMatch(/^[A-Za-z0-9_.:-]{1,128}$/);

    fireEvent.change(within(dialog).getByLabelText('Chế độ'), { target: { value: 'test' } });
    fireEvent.change(within(dialog).getByLabelText('Sample Payload (JSON)'), {
      target: { value: '{"ref":"refs/heads/main"}' },
    });
    fireEvent.click(within(dialog).getByLabelText(/Bỏ qua bước chờ/));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Thực thi Fire' }));

    await waitFor(() => {
      expect(factoriesApi.fireAutomation).toHaveBeenCalledWith(
        'fac_1',
        'auto_live',
        expect.objectContaining({
          delivery_key: deliveryInput.value,
          mode: 'test',
          skip_waits: true,
          sample_payload: { ref: 'refs/heads/main' },
        }),
      );
      expect(screen.getByText(/wi_88/)).toBeInTheDocument();
    });

    // Toggle include_payload on deliveries
    fireEvent.click(screen.getByLabelText(/Hiển thị payload/));
    await waitFor(() => {
      expect(factoriesApi.listIntegrationDeliveries).toHaveBeenLastCalledWith(
        'fac_1',
        expect.objectContaining({ include_payload: true }),
      );
      expect(screen.getByText(/\[REDACTED\]/)).toBeInTheDocument();
    });
  });
});

describe('OperationsTab (Tab 6)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(metricsApi.getFactoryMetrics).mockResolvedValue({
      factory_id: 'fac_1',
      window: { from: '', to: '', timezone: 'UTC', granularity: 'day' },
      as_of: '2026-12-25T00:00:00Z',
      cached: false,
      spend: { total_usd: 42.5 },
      efficiency: {},
      productivity: {},
      scorers: {},
      autonomy: {},
      adoption: {},
      self_improvement: {},
      coverage: { notes: ['spend_ok'] },
    });
    vi.mocked(improvementsApi.listImprovements).mockResolvedValue({
      items: [
        {
          id: 'imp_1',
          worker_slug: 'impl',
          status: 'proposed',
          failure_count: 3,
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
    });
    vi.mocked(improvementsApi.getImprovement).mockResolvedValue({
      proposal: {
        id: 'imp_1',
        worker_slug: 'impl',
        status: 'proposed',
        failure_count: 3,
        created_at: '2026-12-25T00:00:00Z',
      },
      regressions: [
        {
          scorer_result_id: 'sr_fail_1',
          scorer_slug: 'quality',
          score: 0.1,
          passed: false,
          status: 'succeeded',
          is_current: true,
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
      diff_patch: '--- a/worker.md\n+++ b/worker.md',
    });
    vi.mocked(factoriesApi.listWorkItems).mockResolvedValue({
      items: [
        {
          id: 'wi_1',
          title: 'Triển khai API',
          state: 'done',
          source: 'manual',
          definition_snapshot_id: 'def_1',
          created_at: '2026-12-25T00:00:00Z',
          updated_at: '2026-12-25T00:00:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.listFactoryArtifacts).mockResolvedValue({
      items: [
        {
          id: 'art_txt',
          workspace_id: 'ws_default',
          factory_id: 'fac_1',
          work_item_id: 'wi_1',
          kind: 'report',
          title: 'Báo cáo kết quả',
          mime_type: 'text/markdown',
          size_bytes: 128,
          created_by: 'usr_admin',
          created_at: '2026-12-25T00:00:00Z',
        },
        {
          id: 'art_pr',
          workspace_id: 'ws_default',
          factory_id: 'fac_1',
          improvement_id: 'imp_1',
          kind: 'pr_link',
          title: 'PR #12',
          url: 'https://github.com/acme/demo-app/pull/12',
          created_by: 'usr_admin',
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.getWorkspaceSpendLimits).mockResolvedValue({
      workspace_id: 'ws_default',
      dept_id: 'eng',
      shared_limit_usd: 500,
      default_limit_usd: 100,
      period: 'month',
      overrides: { usr_alice: { mode: 'custom_limit', limit_usd: 200 } },
    });
  });

  it('embeds metrics/improvements in Vietnamese, manages artifacts (JSON, multipart, preview, revoke, purge), and updates spend limits', async () => {
    vi.mocked(factoriesApi.uploadArtifactJson).mockResolvedValue({
      artifact: {
        id: 'art_new',
        workspace_id: 'ws_default',
        factory_id: 'fac_1',
        work_item_id: 'wi_1',
        kind: 'plan',
        title: 'Kế hoạch mới',
        created_by: 'usr_admin',
        created_at: '2026-12-25T00:00:00Z',
      },
    });
    vi.mocked(factoriesApi.uploadArtifactMultipart).mockResolvedValue({
      artifact: {
        id: 'art_img',
        workspace_id: 'ws_default',
        factory_id: 'fac_1',
        work_item_id: 'wi_1',
        kind: 'screenshot',
        title: 'Ảnh chụp UI',
        created_by: 'usr_admin',
        created_at: '2026-12-25T00:00:00Z',
      },
    });
    vi.mocked(factoriesApi.fetchArtifactContent).mockResolvedValue({
      blob: new Blob(['# Kết quả OK'], { type: 'text/markdown' }),
      contentType: 'text/markdown',
      filename: 'report.md',
      text: '# Kết quả OK',
    });
    vi.mocked(factoriesApi.revokeArtifact).mockResolvedValue({ revoked: true });
    vi.mocked(factoriesApi.purgeArtifact).mockResolvedValue({ purged: true });
    vi.mocked(factoriesApi.updateWorkspaceSpendLimits).mockResolvedValue({
      workspace_id: 'ws_default',
      dept_id: 'eng',
      shared_limit_usd: 750,
      default_limit_usd: 100,
      period: 'week',
      overrides: { usr_alice: { mode: 'custom_limit', limit_usd: 200 } },
    });

    renderWithProviders(<OperationsTab factory={BASE_FACTORY} />);

    // Embedded Metrics & Improvements in Vietnamese
    await waitFor(() => {
      expect(screen.getByText('Chỉ số nhà máy')).toBeInTheDocument();
      expect(screen.getByText('Đề xuất tự cải tiến')).toBeInTheDocument();
      expect(screen.getByText('Chạy đánh giá ngay')).toBeInTheDocument();
      expect(screen.getByText('42.5')).toBeInTheDocument();
    });

    // Click improvement row to show regressions & diff_patch
    fireEvent.click(screen.getAllByText('imp_1')[0]);
    await waitFor(() => {
      expect(screen.getByText(/Lỗi hồi quy/)).toBeInTheDocument();
      expect(screen.getByText(/\+\+\+ b\/worker\.md/)).toBeInTheDocument();
    });

    // Artifact validation: non-pr_link requires work_item_id
    fireEvent.change(screen.getByLabelText('Tiêu đề *'), { target: { value: 'Kế hoạch mới' } });
    fireEvent.change(screen.getByLabelText(/Nội dung Text/), { target: { value: '# Plan' } });
    fireEvent.click(screen.getByRole('button', { name: 'Tải lên Artifact' }));
    await waitFor(() => {
      expect(screen.getByText(/bắt buộc phải chọn hoặc nhập Work Item ID/)).toBeInTheDocument();
    });

    // JSON upload with work_item_id selected
    fireEvent.change(screen.getByLabelText(/Work Item ID \*/), { target: { value: 'wi_1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Tải lên Artifact' }));
    await waitFor(() => {
      expect(factoriesApi.uploadArtifactJson).toHaveBeenCalledWith(
        'fac_1',
        expect.objectContaining({
          kind: 'plan',
          work_item_id: 'wi_1',
          title: 'Kế hoạch mới',
          content: '# Plan',
        }),
      );
    });

    // Multipart file upload
    fireEvent.change(screen.getByLabelText('Loại Artifact'), { target: { value: 'screenshot' } });
    fireEvent.change(screen.getByLabelText('Tiêu đề *'), { target: { value: 'Ảnh chụp UI' } });
    fireEvent.change(screen.getByLabelText('Work Item ID (nhập tay)'), { target: { value: 'wi_1' } });
    const file = new File(['pngbytes'], 'ui.png', { type: 'image/png' });
    fireEvent.change(screen.getByLabelText('Chọn tệp *'), { target: { files: [file] } });
    fireEvent.click(screen.getByRole('button', { name: 'Tải lên Artifact' }));
    await waitFor(() => {
      expect(factoriesApi.uploadArtifactMultipart).toHaveBeenCalled();
      const formArg = vi.mocked(factoriesApi.uploadArtifactMultipart).mock.calls[0][1];
      expect(formArg).toBeInstanceOf(FormData);
      expect(formArg.get('kind')).toBe('screenshot');
      expect(formArg.get('work_item_id')).toBe('wi_1');
    });

    // Preview artifact content
    await waitFor(() => expect(screen.getByText('Báo cáo kết quả')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Xem trước / Tải về' }));
    await waitFor(() => {
      expect(factoriesApi.fetchArtifactContent).toHaveBeenCalledWith('art_txt');
      expect(screen.getByText('# Kết quả OK')).toBeInTheDocument();
    });

    // Direct pr_link anchor
    const prAnchor = screen.getByRole('link', { name: 'Mở liên kết' });
    expect(prAnchor).toHaveAttribute('href', 'https://github.com/acme/demo-app/pull/12');
    expect(prAnchor).toHaveAttribute('target', '_blank');

    // Revoke & Purge via ConfirmDialog
    fireEvent.click(screen.getAllByRole('button', { name: 'Thu hồi' })[0]);
    await waitFor(() => {
      expect(factoriesApi.revokeArtifact).toHaveBeenCalledWith('art_txt');
    });

    const purgeButtons = screen.getAllByRole('button', { name: 'Xóa vĩnh viễn' });
    fireEvent.click(purgeButtons[0]);
    const confirmDialog = screen.getByRole('alertdialog');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Xóa vĩnh viễn' }));
    await waitFor(() => {
      expect(factoriesApi.purgeArtifact).toHaveBeenCalledWith('art_txt');
    });

    // Workspace Spend Limits GET & PUT
    await waitFor(() => {
      expect((screen.getByLabelText('Hạn mức chung (USD)') as HTMLInputElement).value).toBe('500');
    });
    fireEvent.change(screen.getByLabelText('Hạn mức chung (USD)'), { target: { value: '750' } });
    fireEvent.change(screen.getByLabelText('Chu kỳ'), { target: { value: 'week' } });
    fireEvent.click(screen.getByRole('button', { name: 'Lưu giới hạn chi tiêu' }));
    await waitFor(() => {
      expect(factoriesApi.updateWorkspaceSpendLimits).toHaveBeenCalledWith(
        'ws_default',
        expect.objectContaining({
          shared_limit_usd: 750,
          default_limit_usd: 100,
          period: 'week',
          overrides: { usr_alice: { mode: 'custom_limit', limit_usd: 200 } },
        }),
      );
    });
  });

  it('guards against wildcard "*" workspace for spend limits', async () => {
    renderWithProviders(<OperationsTab factory={{ ...BASE_FACTORY, workspace_id: '*' }} />);
    await waitFor(() => {
      expect(screen.getByText(/Workspace hiện tại là ký tự đại diện/)).toBeInTheDocument();
    });
    expect(factoriesApi.getWorkspaceSpendLimits).not.toHaveBeenCalled();
  });

  it('hides Purge button for revoked artifacts and closes ConfirmDialog when purge fails', async () => {
    vi.mocked(factoriesApi.listFactoryArtifacts).mockResolvedValue({
      items: [
        {
          id: 'art_revoked',
          workspace_id: 'ws_default',
          factory_id: 'fac_1',
          work_item_id: 'wi_1',
          kind: 'report',
          title: 'Artifact đã thu hồi',
          created_by: 'usr_admin',
          created_at: '2026-12-25T00:00:00Z',
          revoked_at: '2026-12-25T01:00:00Z',
        },
        {
          id: 'art_active',
          workspace_id: 'ws_default',
          factory_id: 'fac_1',
          work_item_id: 'wi_1',
          kind: 'report',
          title: 'Artifact đang hoạt động',
          created_by: 'usr_admin',
          created_at: '2026-12-25T00:00:00Z',
        },
      ],
    });
    vi.mocked(factoriesApi.purgeArtifact).mockRejectedValue(
      new ApiError(410, '410 Gone: {"error":"artifact.revoked"}'),
    );

    renderWithProviders(<OperationsTab factory={BASE_FACTORY} />);

    await waitFor(() => {
      expect(screen.getByText('Artifact đã thu hồi')).toBeInTheDocument();
      expect(screen.getByText('Artifact đang hoạt động')).toBeInTheDocument();
    });

    const revokedRow = screen.getByText('Artifact đã thu hồi').closest('tr')!;
    expect(within(revokedRow).queryByRole('button', { name: 'Xóa vĩnh viễn' })).toBeNull();
    expect(within(revokedRow).queryByRole('button', { name: 'Thu hồi' })).toBeNull();

    const activeRow = screen.getByText('Artifact đang hoạt động').closest('tr')!;
    fireEvent.click(within(activeRow).getByRole('button', { name: 'Xóa vĩnh viễn' }));

    const confirmDialog = screen.getByRole('alertdialog');
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Xóa vĩnh viễn' }));

    await waitFor(() => {
      expect(factoriesApi.purgeArtifact).toHaveBeenCalledWith('art_active');
      expect(screen.queryByRole('alertdialog')).toBeNull();
    });
  });
});
