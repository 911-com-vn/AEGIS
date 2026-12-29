import { lazy, Suspense, type KeyboardEvent, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import {
  getActiveDefinitionId,
  getFactory,
  getFactoryDigest,
  pauseFactory,
  resumeFactory,
} from '~/api/factories';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { WorkItemsTab } from '~/components/factory/WorkItemsTab';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { emitToast } from '~/components/ToastHost';
import { exportFactoryZip } from '~/api/paperclip_waves';
import { slidingTabOffset } from '~/lib/wave_f_primitives';

const DefinitionTab = lazy(() =>
  import('~/components/factory/DefinitionTab').then((m) => ({ default: m.DefinitionTab })),
);
const WorkersTab = lazy(() =>
  import('~/components/factory/WorkersTab').then((m) => ({ default: m.WorkersTab })),
);
const EvalTab = lazy(() =>
  import('~/components/factory/EvalTab').then((m) => ({ default: m.EvalTab })),
);
const AutomationsTab = lazy(() =>
  import('~/components/factory/AutomationsTab').then((m) => ({ default: m.AutomationsTab })),
);
const OperationsTab = lazy(() =>
  import('~/components/factory/OperationsTab').then((m) => ({ default: m.OperationsTab })),
);
const AutonomyTab = lazy(() =>
  import('~/components/factory/AutonomyTab').then((m) => ({ default: m.AutonomyTab })),
);
const DecisionsTab = lazy(() =>
  import('~/components/factory/DecisionsTab').then((m) => ({ default: m.DecisionsTab })),
);

const PlaybooksPanel = lazy(() =>
  import('~/components/PlaybooksPanel').then((m) => ({ default: m.PlaybooksPanel })),
);

export type FactoryDetailTabKey =
  | 'work-items'
  | 'definition'
  | 'workers'
  | 'eval'
  | 'automations'
  | 'autonomy'
  | 'decisions'
  | 'playbooks'
  | 'operations';

interface TabConfig {
  key: FactoryDetailTabKey;
  label: string;
}

export const FACTORY_DETAIL_TABS: readonly TabConfig[] = [
  { key: 'work-items', label: 'Công việc' },
  { key: 'definition', label: 'Định nghĩa' },
  { key: 'workers', label: 'Workers' },
  { key: 'eval', label: 'Chấm điểm & Benchmark' },
  { key: 'automations', label: 'Tự động hóa & Tích hợp' },
  { key: 'autonomy', label: 'Tự chủ & Bài học' },
  { key: 'decisions', label: 'Quyết định' },
  { key: 'playbooks', label: 'Sổ tay' },
  { key: 'operations', label: 'Chỉ số, Cải tiến & Artifacts' },
] as const;

function parseTabParam(raw: string | null): FactoryDetailTabKey {
  if (raw && FACTORY_DETAIL_TABS.some((t) => t.key === raw)) {
    return raw as FactoryDetailTabKey;
  }
  return 'work-items';
}

export default function FactoryDetail() {
  const { id = '' } = useParams<{ id: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const tabRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const activeTab = parseTabParam(searchParams.get('tab'));

  const [showDigest, setShowDigest] = useState(false);

  const exportZipMutation = useMutation({
    mutationFn: async () => {
      if (!factoryQuery.data) throw new Error('Chưa tải xong thông tin nhà máy');
      const f = factoryQuery.data;
      const manifest = JSON.stringify(
        {
          id: f.id,
          name: f.name,
          alias: f.alias,
          workspace_id: f.workspace_id,
          description: f.description ?? '',
        },
        null,
        2,
      );
      return exportFactoryZip({
        'factory.json': manifest,
        'README.md': `# ${f.name}\n\nExported portable factory bundle (${f.id}).\n`,
      });
    },
    onSuccess: ({ blob, secretsScrubbed }) => {
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${factoryQuery.data?.alias || id || 'factory'}-bundle.zip`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      emitToast(
        `Đã xuất gói .zip (${blob.size} bytes · đã ẩn ${secretsScrubbed} secret).`,
        'success',
      );
    },
    onError: (err) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const factoryQuery = useQuery({
    queryKey: ['factory', id],
    queryFn: () => getFactory(id),
    enabled: id !== '',
  });

  const digestQuery = useQuery({
    queryKey: ['factory-digest', id],
    queryFn: () => getFactoryDigest(id, 12),
    enabled: id !== '' && showDigest,
  });

  const pauseMutation = useMutation({
    mutationFn: async (nextPaused: boolean) => {
      if (nextPaused) {
        return pauseFactory(id, 'Paused from Admin Console');
      }
      return resumeFactory(id);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['factory', id] });
      void queryClient.invalidateQueries({ queryKey: ['factories'] });
      if (showDigest) {
        void queryClient.invalidateQueries({ queryKey: ['factory-digest', id] });
      }
    },
  });

  function selectTab(nextTab: FactoryDetailTabKey) {
    const next = new URLSearchParams(searchParams);
    next.set('tab', nextTab);
    setSearchParams(next);
  }

  function handleTabKeyDown(e: KeyboardEvent<HTMLButtonElement>, index: number) {
    let nextIndex: number | null = null;
    if (e.key === 'ArrowRight') {
      nextIndex = (index + 1) % FACTORY_DETAIL_TABS.length;
    } else if (e.key === 'ArrowLeft') {
      nextIndex = (index - 1 + FACTORY_DETAIL_TABS.length) % FACTORY_DETAIL_TABS.length;
    } else if (e.key === 'Home') {
      nextIndex = 0;
    } else if (e.key === 'End') {
      nextIndex = FACTORY_DETAIL_TABS.length - 1;
    }
    if (nextIndex === null) return;
    e.preventDefault();
    const target = FACTORY_DETAIL_TABS[nextIndex];
    selectTab(target.key);
    tabRefs.current[nextIndex]?.focus();
  }

  const tabIndex = Math.max(
    0,
    FACTORY_DETAIL_TABS.findIndex((t) => t.key === activeTab),
  );
  const tabSlider = slidingTabOffset(
    tabIndex,
    FACTORY_DETAIL_TABS.map((t) => t.label.length * 8 + 24),
  );

  const factory = factoryQuery.data;
  const activeDefId = getActiveDefinitionId(factory);
  const activeSeq = factory?.active?.seq;

  return (
    <div className="space-y-6">
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Link to="/admin/factories" className="text-sm text-muted-foreground underline">
            ← Nhà máy
          </Link>
          <DelayedLoadingStatus
            loading={factoryQuery.isLoading || factoryQuery.isFetching}
            label="Đang tải nhà máy…"
          />
        </div>

        {factoryQuery.error ? (
          <div className="space-y-3">
            <QueryErrorBanner resource="thông tin nhà máy" error={factoryQuery.error} />
            <div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void factoryQuery.refetch()}
              >
                Thử lại
              </Button>
            </div>
          </div>
        ) : factoryQuery.isLoading ? (
          <p className="text-sm text-muted-foreground">Đang tải chi tiết nhà máy…</p>
        ) : !factory ? (
          <p className="text-sm text-muted-foreground">Không tìm thấy thông tin nhà máy.</p>
        ) : (
          <>
            <div className="flex flex-wrap items-start justify-between gap-4 border-b border-border pb-4">
              <div className="space-y-2">
                <div className="flex flex-wrap items-center gap-2">
                  <h1 className="text-2xl font-semibold text-foreground">{factory.name}</h1>
                  <Badge variant="outline">{factory.workspace_id}</Badge>
                  <Badge variant="secondary">
                    {factory.source === 'git' ? 'Git' : 'Managed'}
                  </Badge>
                  {factory.paused ? (
                    <Badge variant="destructive" title={factory.pause_reason || 'Đã tạm dừng'}>
                      Đã tạm dừng
                    </Badge>
                  ) : null}
                  {activeDefId ? (
                    <Badge variant="default">
                      {activeSeq !== undefined && activeSeq !== null
                        ? `seq #${activeSeq} · ${activeDefId}`
                        : activeDefId}
                    </Badge>
                  ) : (
                    <>
                      <Badge variant="warning">Chưa áp dụng snapshot</Badge>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => selectTab('definition')}
                      >
                        Mở tab Định nghĩa
                      </Button>
                    </>
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                  <span>
                    ID: <code className="rounded bg-muted px-1.5 py-0.5 text-foreground">{factory.id}</code>
                  </span>
                  <span>
                    Alias: <code className="rounded bg-muted px-1.5 py-0.5 text-foreground">{factory.alias}</code>
                  </span>
                  {factory.git?.repo ? (
                    <span>
                      Git: <code className="rounded bg-muted px-1.5 py-0.5 text-foreground">{factory.git.repo}</code>
                    </span>
                  ) : null}
                </div>

                {factory.description ? (
                  <p className="text-sm text-muted-foreground">{factory.description}</p>
                ) : null}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  variant={factory.paused ? 'default' : 'destructive'}
                  size="sm"
                  disabled={pauseMutation.isPending}
                  onClick={() => pauseMutation.mutate(!factory.paused)}
                >
                  {pauseMutation.isPending
                    ? 'Đang cập nhật…'
                    : factory.paused
                      ? 'Tiếp tục nhà máy'
                      : 'Tạm dừng nhà máy'}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => setShowDigest((v) => !v)}
                >
                  {showDigest ? 'Ẩn báo cáo sáng' : 'Báo cáo sáng (12h)'}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={exportZipMutation.isPending}
                  onClick={() => exportZipMutation.mutate()}
                >
                  {exportZipMutation.isPending ? 'Đang xuất .zip…' : 'Export .zip'}
                </Button>
                <Button asChild variant="outline" size="sm">
                  <Link to={`/admin/factories/${factory.id}/metrics`}>Chỉ số toàn trang</Link>
                </Button>
                <Button asChild variant="outline" size="sm">
                  <Link to={`/admin/factories/${factory.id}/improvements`}>
                    Cải tiến toàn trang
                  </Link>
                </Button>
              </div>
            </div>

            {showDigest ? (
              <section
                aria-label="Morning Digest"
                className="rounded-lg border border-border bg-card p-4 space-y-2"
              >
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-sm font-medium text-foreground">
                    Morning Digest (12 giờ gần nhất · dữ liệu Postgres)
                  </h2>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={digestQuery.isFetching}
                    onClick={() => void digestQuery.refetch()}
                  >
                    Làm mới
                  </Button>
                </div>
                {digestQuery.error ? (
                  <QueryErrorBanner resource="báo cáo sáng" error={digestQuery.error} />
                ) : digestQuery.isLoading ? (
                  <p className="text-xs text-muted-foreground">Đang tổng hợp báo cáo sáng…</p>
                ) : digestQuery.data ? (
                  <pre className="overflow-x-auto whitespace-pre-wrap rounded bg-muted/50 p-3 text-xs text-foreground">
                    {digestQuery.data.markdown}
                  </pre>
                ) : null}
              </section>
            ) : null}

            <div className="relative border-b border-border pb-2">
              <div
                className="flex flex-wrap gap-2"
                role="tablist"
                aria-label="Các mục quản trị nhà máy"
              >
                {FACTORY_DETAIL_TABS.map((t, idx) => {
                  const selected = activeTab === t.key;
                  return (
                    <button
                      key={t.key}
                      ref={(el) => {
                        tabRefs.current[idx] = el;
                      }}
                      id={`tab-${t.key}`}
                      type="button"
                      role="tab"
                      aria-selected={selected}
                      aria-controls={`tabpanel-${t.key}`}
                      tabIndex={selected ? 0 : -1}
                      onClick={() => selectTab(t.key)}
                      onKeyDown={(e) => handleTabKeyDown(e, idx)}
                      className="focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-full"
                    >
                      <Badge
                        variant={selected ? 'default' : 'secondary'}
                        className="cursor-pointer px-3 py-1 text-xs"
                      >
                        {t.label}
                      </Badge>
                    </button>
                  );
                })}
              </div>
              <div
                aria-hidden="true"
                data-slot="sliding-tab-indicator"
                className="mt-2 h-0.5 bg-primary transition-all"
                style={{ marginLeft: `${tabSlider.left}px`, width: `${tabSlider.width}px` }}
              />
            </div>

            <div
              role="tabpanel"
              id={`tabpanel-${activeTab}`}
              aria-labelledby={`tab-${activeTab}`}
            >
              {activeTab === 'work-items' && <WorkItemsTab factory={factory} />}
              <Suspense fallback={<div className="py-6 text-sm text-muted-foreground">Đang tải tab…</div>}>
                {activeTab === 'definition' && (
                  <DefinitionTab
                    factory={factory}
                    onDefinitionChanged={() =>
                      void queryClient.invalidateQueries({ queryKey: ['factory', factory.id] })
                    }
                  />
                )}
                {activeTab === 'workers' && <WorkersTab factory={factory} />}
                {activeTab === 'eval' && <EvalTab factory={factory} />}
                {activeTab === 'automations' && <AutomationsTab factory={factory} />}
                {activeTab === 'autonomy' && <AutonomyTab factoryId={factory.id} />}
                {activeTab === 'decisions' && (
                  <DecisionsTab factoryId={factory.id} workspaceId={factory.workspace_id} />
                )}
                {activeTab === 'playbooks' && <PlaybooksPanel key={factory.id} space={{ factoryId: factory.id }} />}
                {activeTab === 'operations' && <OperationsTab factory={factory} />}
              </Suspense>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
