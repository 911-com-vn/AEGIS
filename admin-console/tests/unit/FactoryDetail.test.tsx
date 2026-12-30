import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { configure, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  createMemoryRouter,
  MemoryRouter,
  Route,
  RouterProvider,
  Routes,
  useLocation,
} from 'react-router-dom';
import { ApiError, useAuthStore } from '~/api/client';
import * as factoriesApi from '~/api/factories';
import * as improvementsApi from '~/api/improvements';
import * as metricsApi from '~/api/metrics';
import * as runsApi from '~/api/runs';
import { appRoutes } from '~/App';
import FactoryDetail from '~/screens/FactoryDetail';

vi.mock('~/api/factories', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/factories')>();
  return {
    ...actual,
    getFactory: vi.fn(),
    listWorkItems: vi.fn(),
    listFactoryDefinitions: vi.fn(),
    listFactoryWorkers: vi.fn(),
    listFactoryScorers: vi.fn(),
    listFactoryBenchmarks: vi.fn(),
    listFactoryAutomations: vi.fn(),
    listFactoryIntegrations: vi.fn(),
    listIntegrationDeliveries: vi.fn(),
    listFactoryArtifacts: vi.fn(),
    getWorkspaceSpendLimits: vi.fn(),
  };
});

vi.mock('~/api/metrics');
vi.mock('~/api/improvements');
vi.mock('~/api/runs');

beforeAll(() => {
  // Under parallel Vitest load (6 workers in verify container), lazy tabs can
  // take >1s to mount on first render.
  configure({ asyncUtilTimeout: 5000 });
});

afterAll(() => {
  configure({ asyncUtilTimeout: 1000 });
});

const BASE_FACTORY: factoriesApi.FactoryDetail = {
  id: 'fac_1',
  workspace_id: 'ws_default',
  name: 'Nhà máy Lõi',
  alias: 'nha-may-loi',
  description: 'Nhà máy thử nghiệm toàn bộ F15–F20',
  source: 'managed',
  sync_mode: 'manual',
  active: {
    id: 'fdef_by_id',
    seq: 2,
    sha256: 'abc123def456',
  },
  created_by: 'admin@aegis.local',
  created_at: '2026-12-25T00:00:00Z',
  updated_at: '2026-12-25T00:00:00Z',
};

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="location-probe">{`${loc.pathname}${loc.search}`}</div>;
}

function renderFactoryDetail(initialEntry = '/admin/factories/fac_1') {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route path="/admin/factories" element={<div>Danh sách Nhà máy</div>} />
          <Route
            path="/admin/factories/:id"
            element={
              <>
                <FactoryDetail />
                <LocationProbe />
              </>
            }
          />
          <Route path="/admin/factories/:id/metrics" element={<div>Standalone Metrics</div>} />
          <Route
            path="/admin/factories/:id/improvements"
            element={<div>Standalone Improvements</div>}
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('FactoryDetail screen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.getState().setToken('tok_test', 'admin@aegis.local');

    vi.mocked(factoriesApi.listWorkItems).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listFactoryDefinitions).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listFactoryWorkers).mockResolvedValue({
      factory_id: 'fac_1',
      definition_id: 'fdef_by_id',
      items: [],
      next_cursor: null,
    });
    vi.mocked(factoriesApi.listFactoryScorers).mockResolvedValue({
      factory_id: 'fac_1',
      definition_snapshot_id: 'fdef_by_id',
      items: [],
      next_cursor: null,
    });
    vi.mocked(factoriesApi.listFactoryBenchmarks).mockResolvedValue({
      factory_id: 'fac_1',
      definition_snapshot_id: 'fdef_by_id',
      items: [],
      runs: [],
      next_cursor: null,
    });
    vi.mocked(factoriesApi.listFactoryAutomations).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listFactoryIntegrations).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listIntegrationDeliveries).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listFactoryArtifacts).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.getWorkspaceSpendLimits).mockResolvedValue({
      workspace_id: 'ws_default',
      shared_limit_usd: 100,
      default_limit_usd: 25,
      period: 'month',
      overrides: {},
    });
    vi.mocked(metricsApi.getFactoryMetrics).mockResolvedValue({
      factory_id: 'fac_1',
      window: {
        from: '2026-12-18',
        to: '2026-12-25',
        timezone: 'UTC',
        granularity: 'day',
      },
      as_of: '2026-12-25T00:00:00Z',
      cached: false,
      spend: { total_usd: 12.5 },
      efficiency: {},
      productivity: {},
      scorers: {},
      autonomy: {},
      adoption: {},
      self_improvement: {},
      coverage: {},
    });
    vi.mocked(improvementsApi.listImprovements).mockResolvedValue({ items: [] });
    vi.mocked(runsApi.getAttention).mockResolvedValue({
      items: [],
      counts: { approvals: 0, failed_runs: 0, total: 0 },
    });
  });

  it('renders header with active.id normalization, badges, breadcrumb, and standalone quick links', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue(BASE_FACTORY);

    renderFactoryDetail();

    expect(await screen.findByRole('heading', { name: 'Nhà máy Lõi' })).toBeInTheDocument();
    expect(screen.getByText('fac_1')).toBeInTheDocument();
    expect(screen.getByText('nha-may-loi')).toBeInTheDocument();
    expect(screen.getByText('ws_default')).toBeInTheDocument();
    expect(screen.getByText('Managed')).toBeInTheDocument();
    expect(screen.getByText('seq #2 · fdef_by_id')).toBeInTheDocument();

    const backLink = screen.getByRole('link', { name: '← Nhà máy' });
    expect(backLink).toHaveAttribute('href', '/admin/factories');

    const metricsLink = screen.getByRole('link', { name: 'Chỉ số toàn trang' });
    expect(metricsLink).toHaveAttribute('href', '/admin/factories/fac_1/metrics');

    const improvementsLink = screen.getByRole('link', { name: 'Cải tiến toàn trang' });
    expect(improvementsLink).toHaveAttribute('href', '/admin/factories/fac_1/improvements');
  });

  it('normalizes active.definition_id when active.id is absent and handles Git source badge', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue({
      ...BASE_FACTORY,
      source: 'git',
      git: { repo: 'github.com:acme/demo-app', ref: 'main' },
      active: {
        definition_id: 'fdef_from_list_dto',
      },
    });

    renderFactoryDetail();

    expect(await screen.findByText('fdef_from_list_dto')).toBeInTheDocument();
    expect(screen.getByText('Git')).toBeInTheDocument();
    expect(screen.getByText('github.com:acme/demo-app')).toBeInTheDocument();
  });

  it('shows warning badge when no active snapshot exists and jumps to definition tab on button click', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue({
      ...BASE_FACTORY,
      active: null,
    });

    renderFactoryDetail();

    expect(await screen.findByText('Chưa áp dụng snapshot')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Mở tab Định nghĩa' }));

    expect(screen.getByRole('tab', { name: 'Định nghĩa' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      '/admin/factories/fac_1?tab=definition',
    );
  });

  it('renders QueryErrorBanner and retries getFactory when clicking Thử lại', async () => {
    vi.mocked(factoriesApi.getFactory)
      .mockRejectedValueOnce(new ApiError(500, '500 Internal Server Error: db unavailable'))
      .mockResolvedValueOnce(BASE_FACTORY);

    renderFactoryDetail();

    expect(await screen.findByRole('alert')).toHaveTextContent('Failed to load thông tin nhà máy');
    fireEvent.click(screen.getByRole('button', { name: 'Thử lại' }));

    await waitFor(() => expect(factoriesApi.getFactory).toHaveBeenCalledTimes(2));
    expect(await screen.findByRole('heading', { name: 'Nhà máy Lõi' })).toBeInTheDocument();
  });

  it('switches across all 6 tabs and updates ?tab= search param', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue(BASE_FACTORY);

    renderFactoryDetail();

    await screen.findByRole('heading', { name: 'Nhà máy Lõi' });

    // Default tab: work-items
    const workItemsTab = screen.getByRole('tab', { name: 'Công việc' });
    expect(workItemsTab).toHaveAttribute('aria-selected', 'true');
    expect(await screen.findByText('Tạo Công việc mới')).toBeInTheDocument();

    // Tab 2: definition
    fireEvent.click(screen.getByRole('tab', { name: 'Định nghĩa' }));
    expect(screen.getByRole('tab', { name: 'Định nghĩa' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=definition');
    expect(await screen.findByText('Lịch sử Snapshot Định nghĩa')).toBeInTheDocument();

    // Tab 3: workers
    fireEvent.click(screen.getByRole('tab', { name: 'Workers' }));
    expect(screen.getByRole('tab', { name: 'Workers' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=workers');
    expect(await screen.findByText('Danh sách Workers hiệu lực')).toBeInTheDocument();

    // Tab 4: eval
    fireEvent.click(screen.getByRole('tab', { name: 'Chấm điểm & Benchmark' }));
    expect(screen.getByRole('tab', { name: 'Chấm điểm & Benchmark' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=eval');
    expect(await screen.findByText('Bộ chấm điểm (Scorers)')).toBeInTheDocument();

    // Tab 5: automations
    fireEvent.click(screen.getByRole('tab', { name: 'Tự động hóa & Tích hợp' }));
    expect(screen.getByRole('tab', { name: 'Tự động hóa & Tích hợp' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=automations');
    expect(await screen.findByText('Danh sách Automations')).toBeInTheDocument();

    // Tab 6: operations
    fireEvent.click(screen.getByRole('tab', { name: 'Chỉ số, Cải tiến & Artifacts' }));
    expect(screen.getByRole('tab', { name: 'Chỉ số, Cải tiến & Artifacts' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=operations');
    expect(await screen.findByText('Quản lý Artifacts')).toBeInTheDocument();
    expect(screen.getByText('Chỉ số, Cải tiến & Artifacts (F20)')).toBeInTheDocument();
  }, 15000);

  it('initializes from ?tab= URL parameter and supports keyboard ArrowRight/Home/End navigation', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue(BASE_FACTORY);

    renderFactoryDetail('/admin/factories/fac_1?tab=eval');

    const evalTab = await screen.findByRole('tab', { name: 'Chấm điểm & Benchmark' });
    expect(evalTab).toHaveAttribute('aria-selected', 'true');
    expect(await screen.findByText('Bộ chấm điểm (Scorers)')).toBeInTheDocument();

    fireEvent.keyDown(evalTab, { key: 'ArrowRight' });
    expect(screen.getByRole('tab', { name: 'Tự động hóa & Tích hợp' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=automations');

    fireEvent.keyDown(screen.getByRole('tab', { name: 'Tự động hóa & Tích hợp' }), {
      key: 'Home',
    });
    expect(screen.getByRole('tab', { name: 'Công việc' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=work-items');

    fireEvent.keyDown(screen.getByRole('tab', { name: 'Công việc' }), { key: 'End' });
    expect(screen.getByRole('tab', { name: 'Chỉ số, Cải tiến & Artifacts' })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(screen.getByTestId('location-probe')).toHaveTextContent('?tab=operations');
  });

  it('falls back to work-items when ?tab= is unrecognized', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue(BASE_FACTORY);

    renderFactoryDetail('/admin/factories/fac_1?tab=nonexistent');

    const defaultTab = await screen.findByRole('tab', { name: 'Công việc' });
    expect(defaultTab).toHaveAttribute('aria-selected', 'true');
  });

  it('wires /admin/factories/:id in App appRoutes while keeping /metrics and /improvements routes intact', async () => {
    vi.mocked(factoriesApi.getFactory).mockResolvedValue(BASE_FACTORY);

    const adminRoute = appRoutes.find((r) => r.path === '/admin');
    const childPaths = (adminRoute?.children ?? []).map((c) => c.path);
    expect(childPaths).toContain('factories');
    expect(childPaths).toContain('factories/:id');
    expect(childPaths).toContain('factories/:id/metrics');
    expect(childPaths).toContain('factories/:id/improvements');

    const router = createMemoryRouter(appRoutes, {
      initialEntries: ['/admin/factories/fac_1?tab=workers'],
    });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });

    render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );

    expect(await screen.findByRole('heading', { name: 'Nhà máy Lõi' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Workers' })).toHaveAttribute('aria-selected', 'true');
    expect(await screen.findByText('Danh sách Workers hiệu lực')).toBeInTheDocument();
  });
});
