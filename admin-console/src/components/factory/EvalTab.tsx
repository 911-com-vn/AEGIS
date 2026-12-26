import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError } from '~/api/client';
import {
  cancelBenchmarkRun,
  formatTenthsUsd,
  getBenchmarkRun,
  launchBenchmarkRun,
  listFactoryBenchmarks,
  listFactoryScorers,
  listRunBrokerTraces,
  listScorerResults,
  promoteBenchmarkTask,
  recordManualScorerResult,
  type FactoryDetail,
} from '~/api/factories';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';

export interface EvalTabProps {
  factory: FactoryDetail;
}

const REPO_REF_PATTERN = /^[a-zA-Z0-9._-]+:[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+@[0-9a-fA-F]{40}$/;

function isDefinitionNotActiveError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false;
  return err.status === 409 || err.message.includes('definition_not_active');
}

function formatErrorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function formatPercent(ratio: number | null | undefined): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return '—';
  return `${Math.round(ratio * 100)}%`;
}

export function EvalTab({ factory }: EvalTabProps) {
  const qc = useQueryClient();

  // --- Queries ---
  const scorersQuery = useQuery({
    queryKey: ['factory-scorers', factory.id],
    queryFn: () => listFactoryScorers(factory.id, { include_stats: true }),
    enabled: factory.id !== '',
    retry: false,
  });

  const benchmarksQuery = useQuery({
    queryKey: ['factory-benchmarks', factory.id],
    queryFn: () => listFactoryBenchmarks(factory.id),
    enabled: factory.id !== '',
    retry: false,
  });

  const scorers = scorersQuery.data?.items ?? [];
  const suites = benchmarksQuery.data?.items ?? [];
  const recentRuns = benchmarksQuery.data?.runs ?? [];

  const definitionNotActive =
    isDefinitionNotActiveError(scorersQuery.error) ||
    isDefinitionNotActiveError(benchmarksQuery.error);

  // --- Scorer inspection & manual scoring ---
  const [selectedScorer, setSelectedScorer] = useState('');
  useEffect(() => {
    if (!selectedScorer && scorers.length > 0) {
      setSelectedScorer(scorers[0].slug);
    }
  }, [scorers, selectedScorer]);

  const resultsQuery = useQuery({
    queryKey: ['scorer-results', factory.id, selectedScorer],
    queryFn: () => listScorerResults(selectedScorer, { factory_id: factory.id, limit: 50 }),
    enabled: factory.id !== '' && selectedScorer !== '' && !definitionNotActive,
    retry: false,
  });

  const [manualRunId, setManualRunId] = useState('');
  const [manualError, setManualError] = useState<string | null>(null);
  const manualScoreMut = useMutation({
    mutationFn: () =>
      recordManualScorerResult(selectedScorer, {
        factory_id: factory.id,
        run_id: manualRunId.trim(),
      }),
    onSuccess: (res) => {
      setManualError(null);
      setManualRunId('');
      emitToast(`Đã ghi nhận yêu cầu chấm điểm (${res.scorer_result_id})`, 'success');
      void qc.invalidateQueries({ queryKey: ['scorer-results', factory.id, selectedScorer] });
      void qc.invalidateQueries({ queryKey: ['factory-scorers', factory.id] });
    },
    onError: (err) => {
      setManualError(formatErrorMessage(err));
    },
  });

  // --- Benchmark launch & run detail ---
  const [launchSuite, setLaunchSuite] = useState('');
  useEffect(() => {
    if (!launchSuite && suites.length > 0) {
      setLaunchSuite(suites[0].slug);
    }
  }, [suites, launchSuite]);

  const [budgetUsd, setBudgetUsd] = useState('5');
  const [judgeBudgetUsd, setJudgeBudgetUsd] = useState('');
  const [repetitions, setRepetitions] = useState('1');
  const [maxParallel, setMaxParallel] = useState('1');
  const [configurationsText, setConfigurationsText] = useState('');
  const [launchError, setLaunchError] = useState<string | null>(null);

  const [selectedRunId, setSelectedRunId] = useState('');
  useEffect(() => {
    if (!selectedRunId && recentRuns.length > 0) {
      setSelectedRunId(recentRuns[0].id);
    }
  }, [recentRuns, selectedRunId]);

  const launchMut = useMutation({
    mutationFn: () => {
      const parsedBudget = Number(budgetUsd);
      if (!Number.isFinite(parsedBudget) || parsedBudget <= 0) {
        throw new Error('Ngân sách (budget_usd) phải lớn hơn 0.');
      }
      const parsedReps = Number(repetitions);
      const parsedParallel = Number(maxParallel);
      const parsedJudgeBudget = judgeBudgetUsd.trim() ? Number(judgeBudgetUsd) : undefined;
      const configs = configurationsText
        .split(',')
        .map((c) => c.trim())
        .filter(Boolean);
      return launchBenchmarkRun(factory.id, launchSuite, {
        budget_usd: parsedBudget,
        judge_budget_usd:
          parsedJudgeBudget !== undefined && Number.isFinite(parsedJudgeBudget)
            ? parsedJudgeBudget
            : undefined,
        repetitions: Number.isFinite(parsedReps) && parsedReps > 0 ? parsedReps : 1,
        max_parallel: Number.isFinite(parsedParallel) && parsedParallel > 0 ? parsedParallel : 1,
        configurations: configs.length > 0 ? configs : undefined,
      });
    },
    onSuccess: (res) => {
      setLaunchError(null);
      setSelectedRunId(res.id);
      emitToast(`Đã khởi chạy Benchmark (${res.id})`, 'success');
      void qc.invalidateQueries({ queryKey: ['factory-benchmarks', factory.id] });
    },
    onError: (err) => {
      setLaunchError(formatErrorMessage(err));
    },
  });

  const cancelMut = useMutation({
    mutationFn: (runId: string) => cancelBenchmarkRun(runId),
    onSuccess: (res) => {
      emitToast(`Đã hủy benchmark run ${res.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['factory-benchmarks', factory.id] });
      void qc.invalidateQueries({ queryKey: ['benchmark-run', res.id] });
    },
    onError: (err) => {
      emitToast(`Không thể hủy benchmark: ${formatErrorMessage(err)}`, 'error');
    },
  });

  const runDetailQuery = useQuery({
    queryKey: ['benchmark-run', selectedRunId],
    queryFn: () => getBenchmarkRun(selectedRunId),
    enabled: selectedRunId !== '' && !definitionNotActive,
    retry: false,
  });

  // --- Candidate Diff Mode (F18) ---
  const [diffRunA, setDiffRunA] = useState('');
  const [diffRunB, setDiffRunB] = useState('');
  const [diffFetchKey, setDiffFetchKey] = useState<{ a: string; b: string } | null>(null);
  const diffQueryA = useQuery({
    queryKey: ['benchmark-diff-a', diffFetchKey?.a ?? ''],
    queryFn: () => getBenchmarkRun(diffFetchKey!.a),
    enabled: Boolean(diffFetchKey?.a),
    retry: false,
  });
  const diffQueryB = useQuery({
    queryKey: ['benchmark-diff-b', diffFetchKey?.b ?? ''],
    queryFn: () => getBenchmarkRun(diffFetchKey!.b),
    enabled: Boolean(diffFetchKey?.b),
    retry: false,
  });

  // --- Broker traces per trial run_id ---
  const [traceRunId, setTraceRunId] = useState('');
  const brokerTracesQuery = useQuery({
    queryKey: ['run-broker-traces', traceRunId],
    queryFn: () => listRunBrokerTraces(traceRunId),
    enabled: traceRunId !== '',
    retry: false,
  });

  // --- Promote Task ---
  const repoRefHint = useMemo(() => {
    const gitRepo = factory.git?.repo?.trim();
    if (gitRepo) {
      return `${gitRepo}@1111111111111111111111111111111111111111`;
    }
    const summaryName = factory.active?.summary?.name;
    if (summaryName) {
      return `github.com:acme/demo-app@1111111111111111111111111111111111111111`;
    }
    return 'github.com:acme/demo-app@1111111111111111111111111111111111111111';
  }, [factory]);

  const [promoteSuite, setPromoteSuite] = useState('');
  useEffect(() => {
    if (!promoteSuite && suites.length > 0) {
      setPromoteSuite(suites[0].slug);
    }
  }, [suites, promoteSuite]);

  const [taskSlug, setTaskSlug] = useState('');
  const [promoteTitle, setPromoteTitle] = useState('');
  const [promoteWorkItemId, setPromoteWorkItemId] = useState('');
  const [promoteRunId, setPromoteRunId] = useState('');
  const [promoteScorerResultId, setPromoteScorerResultId] = useState('');
  const [repoRef, setRepoRef] = useState('');
  const [promoteError, setPromoteError] = useState<string | null>(null);
  const [promotedYaml, setPromotedYaml] = useState<string | null>(null);
  const [promotedCriteria, setPromotedCriteria] = useState<string | null>(null);

  const promoteMut = useMutation({
    mutationFn: () => {
      const slug = taskSlug.trim();
      const ref = repoRef.trim();
      if (!slug) {
        throw new Error('Vui lòng nhập task_slug.');
      }
      if (!REPO_REF_PATTERN.test(ref)) {
        throw new Error('repo_ref phải khớp định dạng <forge>:<owner>/<repo>@<40-hex>.');
      }
      const targetSuite = promoteSuite || suites[0]?.slug || 'regression';
      return promoteBenchmarkTask(factory.id, targetSuite, {
        task_slug: slug,
        title: promoteTitle.trim() || undefined,
        work_item_id: promoteWorkItemId.trim() || undefined,
        run_id: promoteRunId.trim() || undefined,
        scorer_result_id: promoteScorerResultId.trim() || undefined,
        repo_ref: ref,
      });
    },
    onSuccess: (res) => {
      setPromoteError(null);
      setPromotedYaml(res.yaml);
      setPromotedCriteria(res.draft_success_criteria);
      emitToast(`Đã tạo task benchmark "${res.task_slug}"`, 'success');
    },
    onError: (err) => {
      setPromoteError(formatErrorMessage(err));
    },
  });

  if (definitionNotActive) {
    return (
      <div
        role="alert"
        className="rounded-lg border border-border bg-muted/40 p-4 space-y-2 text-sm"
      >
        <h2 className="font-semibold text-base">Chưa có định nghĩa đang hoạt động</h2>
        <p className="text-muted-foreground">
          Nhà máy hiện chưa có snapshot định nghĩa nào được kích hoạt (409 definition_not_active).
          Vui lòng chuyển sang tab <strong>Định nghĩa</strong> để Kiểm tra (Validate) &amp; Áp dụng
          (Apply) hoặc Đồng bộ Git trước khi sử dụng Chấm điểm &amp; Benchmark.
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h2 className="text-lg font-semibold">Chấm điểm &amp; Benchmark (F18)</h2>
          <p className="text-sm text-muted-foreground">
            Quản lý bộ chấm điểm (Scorers), chạy kiểm thử Benchmark, xem Broker Traces và thăng hạng task mẫu.
          </p>
        </div>
        <DelayedLoadingStatus
          loading={scorersQuery.isLoading || benchmarksQuery.isLoading}
          label="Đang tải dữ liệu đánh giá…"
        />
      </div>

      {scorersQuery.error && !isDefinitionNotActiveError(scorersQuery.error) && (
        <QueryErrorBanner resource="scorers" error={scorersQuery.error} />
      )}
      {benchmarksQuery.error && !isDefinitionNotActiveError(benchmarksQuery.error) && (
        <QueryErrorBanner resource="benchmarks" error={benchmarksQuery.error} />
      )}

      {/* Section 1: Scorers */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Bộ chấm điểm (Scorers)</CardTitle>
          <CardDescription>
            Thống kê 24 giờ gần nhất, danh sách nhãn chấm điểm và chấm lại thủ công theo run terminal.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {scorers.length === 0 && !scorersQuery.isLoading ? (
            <EmptyState
              message="Chưa cấu hình scorer nào."
              hint="Thêm file scorers/<slug>/scorer.md trong tab Định nghĩa."
            />
          ) : (
            <div className="grid gap-3 md:grid-cols-2">
              {scorers.map((sc) => {
                const isSelected = sc.slug === selectedScorer;
                return (
                  <div
                    key={sc.slug}
                    className={`rounded-md border p-3 space-y-2 transition-colors ${
                      isSelected ? 'border-primary bg-muted/40' : 'border-border'
                    }`}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <div className="font-medium">{sc.name}</div>
                        <div className="text-xs font-mono text-muted-foreground">{sc.slug}</div>
                      </div>
                      <div className="flex items-center gap-1.5">
                        <Badge variant={sc.enabled ? 'default' : 'secondary'}>
                          {sc.enabled ? 'Đang bật' : 'Đang tắt'}
                        </Badge>
                        <Button
                          size="sm"
                          variant={isSelected ? 'default' : 'outline'}
                          onClick={() => setSelectedScorer(sc.slug)}
                        >
                          {isSelected ? 'Đang chọn' : 'Xem kết quả'}
                        </Button>
                      </div>
                    </div>
                    {sc.description && (
                      <p className="text-xs text-muted-foreground">{sc.description}</p>
                    )}
                    <div className="flex flex-wrap gap-2 text-xs text-muted-foreground">
                      <span>Mục tiêu: {sc.target.kind}</span>
                      {sc.target.workers.length > 0 && (
                        <span>Workers: {sc.target.workers.join(', ')}</span>
                      )}
                      {sc.target.stages.length > 0 && (
                        <span>Stages: {sc.target.stages.join(', ')}</span>
                      )}
                      {sc.passing_score !== null && sc.passing_score !== undefined && (
                        <span>Điểm đạt: {sc.passing_score}</span>
                      )}
                      {sc.sampling_rate !== null && sc.sampling_rate !== undefined && (
                        <span>Lấy mẫu: {sc.sampling_rate}%</span>
                      )}
                    </div>
                    {sc.labels.length > 0 && (
                      <div className="flex flex-wrap gap-1.5">
                        {sc.labels.map((l) => (
                          <Badge key={l.value} variant="outline">
                            {l.value}: {l.score}
                          </Badge>
                        ))}
                      </div>
                    )}
                    {sc.stats_24h && (
                      <div className="grid grid-cols-3 gap-2 rounded bg-muted/50 p-2 text-xs">
                        <div>
                          <div className="text-muted-foreground">Tỷ lệ đạt 24h</div>
                          <div className="font-semibold">
                            {formatPercent(sc.stats_24h.pass_rate)}
                          </div>
                        </div>
                        <div>
                          <div className="text-muted-foreground">Đã chấm</div>
                          <div className="font-semibold">{sc.stats_24h.scored}</div>
                        </div>
                        <div>
                          <div className="text-muted-foreground">Không xác định</div>
                          <div className="font-semibold">{sc.stats_24h.unknown}</div>
                        </div>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {selectedScorer && (
            <div className="rounded-md border border-border p-3 space-y-3">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <h3 className="text-sm font-semibold">
                  Kết quả chấm điểm: <span className="font-mono">{selectedScorer}</span>
                </h3>
                <DelayedLoadingStatus
                  loading={resultsQuery.isLoading}
                  label="Đang tải kết quả…"
                />
              </div>

              <form
                noValidate
                className="flex flex-wrap items-end gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!manualRunId.trim()) {
                    setManualError('Vui lòng nhập run_id cần chấm điểm.');
                    return;
                  }
                  manualScoreMut.mutate();
                }}
              >
                <div className="flex-1 min-w-[220px] space-y-1">
                  <Label htmlFor="manual-score-run-id">Run ID (trạng thái terminal)</Label>
                  <Input
                    id="manual-score-run-id"
                    placeholder="run_..."
                    value={manualRunId}
                    onChange={(e) => setManualRunId(e.target.value)}
                  />
                </div>
                <Button type="submit" size="sm" disabled={manualScoreMut.isPending}>
                  {manualScoreMut.isPending ? 'Đang gửi…' : 'Ghi điểm thủ công'}
                </Button>
              </form>
              {manualError && (
                <p role="alert" className="text-xs text-destructive">
                  {manualError}
                </p>
              )}

              {resultsQuery.error && (
                <QueryErrorBanner resource="scorer-results" error={resultsQuery.error} />
              )}

              <div className="rounded-md border border-border overflow-x-auto">
                <table className="w-full text-xs">
                  <thead className="bg-muted/50">
                    <tr>
                      <th className="text-left p-2">ID</th>
                      <th className="text-left p-2">Run / Work Item</th>
                      <th className="text-left p-2">Trạng thái</th>
                      <th className="text-left p-2">Phân loại / Điểm</th>
                      <th className="text-left p-2">Chi phí</th>
                      <th className="text-left p-2">Lý do</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(resultsQuery.data?.items ?? []).map((r) => (
                      <tr key={r.id} className="border-t border-border">
                        <td className="p-2 font-mono">{r.id}</td>
                        <td className="p-2 font-mono">
                          {r.run_id ?? '—'}
                          {r.work_item_id ? ` / ${r.work_item_id}` : ''}
                        </td>
                        <td className="p-2">
                          <Badge
                            variant={
                              r.passed === true
                                ? 'success'
                                : r.passed === false
                                  ? 'destructive'
                                  : 'secondary'
                            }
                          >
                            {r.status}
                          </Badge>
                        </td>
                        <td className="p-2">
                          {r.classification ?? '—'} ({r.score ?? '—'})
                        </td>
                        <td className="p-2 font-mono">{formatTenthsUsd(r.cost?.tenths)}</td>
                        <td className="p-2 max-w-[260px] truncate" title={r.reasoning ?? ''}>
                          {r.reasoning ?? '—'}
                        </td>
                      </tr>
                    ))}
                    {(resultsQuery.data?.items ?? []).length === 0 && (
                      <tr>
                        <td colSpan={6} className="p-3 text-center text-muted-foreground">
                          Chưa có kết quả chấm điểm cho scorer này.
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 2: Benchmarks */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Benchmark Suites &amp; Lần chạy</CardTitle>
          <CardDescription>
            Khởi chạy đánh giá theo ngân sách USD, theo dõi tỷ lệ đạt từng cấu hình và kiểm tra Broker Traces.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-5">
          {suites.length === 0 && !benchmarksQuery.isLoading ? (
            <EmptyState
              message="Chưa có benchmark suite nào."
              hint="Thêm benchmarks/<suite>/suite.yaml trong tab Định nghĩa."
            />
          ) : (
            <div className="grid gap-3 md:grid-cols-2">
              {suites.map((suite) => (
                <div key={suite.slug} className="rounded-md border border-border p-3 space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <div>
                      <div className="font-medium">{suite.name}</div>
                      <div className="text-xs font-mono text-muted-foreground">{suite.slug}</div>
                    </div>
                    <div className="flex items-center gap-1">
                      {suite.practice_clone?.enabled ? (
                        <Badge variant="secondary" title={`templateDb: ${suite.practice_clone.templateDb || '—'}`}>
                          practice_clone: {suite.practice_clone.templateDb || 'on'}
                        </Badge>
                      ) : null}
                      <Badge variant="outline">{suite.task_count} task</Badge>
                    </div>
                  </div>
                  <div className="text-xs text-muted-foreground">
                    Cấu hình: {suite.configurations.join(', ') || '—'}
                  </div>
                  <div className="text-xs text-muted-foreground">
                    Tasks: {suite.tasks.join(', ') || '—'}
                  </div>
                  {suite.latest_run && (
                    <div className="text-xs">
                      Lần chạy gần nhất:{' '}
                      <button
                        type="button"
                        className="font-mono underline"
                        onClick={() => setSelectedRunId(suite.latest_run!.id)}
                      >
                        {suite.latest_run.id}
                      </button>{' '}
                      ({suite.latest_run.status})
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

          {/* Launch Benchmark Form */}
          {suites.length > 0 && (
            <form
              noValidate
              className="rounded-md border border-border p-3 space-y-3"
              onSubmit={(e) => {
                e.preventDefault();
                launchMut.mutate();
              }}
            >
              <h3 className="text-sm font-semibold">Chạy Benchmark mới</h3>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
                <div className="space-y-1">
                  <Label htmlFor="bench-suite">Suite</Label>
                  <select
                    id="bench-suite"
                    className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                    value={launchSuite}
                    onChange={(e) => setLaunchSuite(e.target.value)}
                  >
                    {suites.map((s) => (
                      <option key={s.slug} value={s.slug}>
                        {s.name} ({s.slug})
                      </option>
                    ))}
                  </select>
                </div>
                <div className="space-y-1">
                  <Label htmlFor="bench-budget">Ngân sách USD (&gt; 0) *</Label>
                  <Input
                    id="bench-budget"
                    type="number"
                    step="0.01"
                    min="0.01"
                    value={budgetUsd}
                    onChange={(e) => setBudgetUsd(e.target.value)}
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="bench-judge-budget">Ngân sách Judge USD</Label>
                  <Input
                    id="bench-judge-budget"
                    type="number"
                    step="0.01"
                    min="0"
                    placeholder="Tùy chọn"
                    value={judgeBudgetUsd}
                    onChange={(e) => setJudgeBudgetUsd(e.target.value)}
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="bench-reps">Số lần lặp</Label>
                  <Input
                    id="bench-reps"
                    type="number"
                    min="1"
                    value={repetitions}
                    onChange={(e) => setRepetitions(e.target.value)}
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="bench-parallel">Song song tối đa</Label>
                  <Input
                    id="bench-parallel"
                    type="number"
                    min="1"
                    value={maxParallel}
                    onChange={(e) => setMaxParallel(e.target.value)}
                  />
                </div>
              </div>
              <div className="flex flex-wrap items-end gap-3">
                <div className="flex-1 min-w-[240px] space-y-1">
                  <Label htmlFor="bench-configs">Cấu hình (phân tách dấu phẩy, để trống = tất cả)</Label>
                  <Input
                    id="bench-configs"
                    placeholder="baseline, candidate"
                    value={configurationsText}
                    onChange={(e) => setConfigurationsText(e.target.value)}
                  />
                </div>
                <Button type="submit" disabled={launchMut.isPending || !launchSuite}>
                  {launchMut.isPending ? 'Đang khởi chạy…' : 'Chạy Benchmark'}
                </Button>
              </div>
              {launchError && (
                <p role="alert" className="text-xs text-destructive">
                  {launchError}
                </p>
              )}
            </form>
          )}

          {/* Recent Runs */}
          {recentRuns.length > 0 && (
            <div className="space-y-2">
              <h3 className="text-sm font-semibold">Các lần chạy gần đây</h3>
              <div className="rounded-md border border-border overflow-x-auto">
                <table className="w-full text-xs">
                  <thead className="bg-muted/50">
                    <tr>
                      <th className="text-left p-2">Run ID</th>
                      <th className="text-left p-2">Suite</th>
                      <th className="text-left p-2">Trạng thái</th>
                      <th className="text-left p-2">Thời gian tạo</th>
                      <th className="text-right p-2">Hành động</th>
                    </tr>
                  </thead>
                  <tbody>
                    {recentRuns.map((r) => {
                      const canCancel = r.status === 'queued' || r.status === 'running';
                      return (
                        <tr key={r.id} className="border-t border-border">
                          <td className="p-2 font-mono">{r.id}</td>
                          <td className="p-2">{r.suite_slug}</td>
                          <td className="p-2">
                            <Badge variant={r.status === 'completed' ? 'success' : 'secondary'}>
                              {r.status}
                            </Badge>
                          </td>
                          <td className="p-2">{r.created_at}</td>
                          <td className="p-2 text-right space-x-2">
                            <Button
                              size="sm"
                              variant={selectedRunId === r.id ? 'default' : 'outline'}
                              onClick={() => setSelectedRunId(r.id)}
                            >
                              Chi tiết
                            </Button>
                            {canCancel && (
                              <Button
                                size="sm"
                                variant="destructive"
                                disabled={cancelMut.isPending}
                                onClick={() => cancelMut.mutate(r.id)}
                              >
                                Hủy
                              </Button>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {/* Run Detail Report */}
          {selectedRunId && (
            <div className="rounded-md border border-border p-3 space-y-3">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <h3 className="text-sm font-semibold">
                  Chi tiết Benchmark Run: <span className="font-mono">{selectedRunId}</span>
                </h3>
                <DelayedLoadingStatus
                  loading={runDetailQuery.isLoading}
                  label="Đang tải chi tiết run…"
                />
              </div>
              {runDetailQuery.error && (
                <QueryErrorBanner resource="benchmark-run" error={runDetailQuery.error} />
              )}
              {runDetailQuery.data && (
                <div className="space-y-3">
                  <div className="grid gap-2 sm:grid-cols-4 text-xs">
                    <div className="rounded border border-border p-2">
                      <div className="text-muted-foreground">Trạng thái</div>
                      <div className="font-semibold">{runDetailQuery.data.status}</div>
                    </div>
                    <div className="rounded border border-border p-2">
                      <div className="text-muted-foreground">Chi phí chạy</div>
                      <div className="font-semibold font-mono">
                        {formatTenthsUsd(runDetailQuery.data.cost.run_cost_tenths)}
                      </div>
                    </div>
                    <div className="rounded border border-border p-2">
                      <div className="text-muted-foreground">Chi phí Judge</div>
                      <div className="font-semibold font-mono">
                        {formatTenthsUsd(runDetailQuery.data.cost.judge_cost_tenths)}
                      </div>
                    </div>
                    <div className="rounded border border-border p-2">
                      <div className="text-muted-foreground">Tổng chi phí</div>
                      <div className="font-semibold font-mono">
                        {formatTenthsUsd(runDetailQuery.data.cost.total_tenths)}
                      </div>
                    </div>
                  </div>

                  {Object.keys(runDetailQuery.data.counts ?? {}).length > 0 && (
                    <div className="flex flex-wrap gap-2 text-xs">
                      {Object.entries(runDetailQuery.data.counts).map(([k, v]) => (
                        <Badge key={k} variant="outline">
                          {k}: {v}
                        </Badge>
                      ))}
                    </div>
                  )}

                  {runDetailQuery.data.configurations.length > 0 && (
                    <div className="space-y-1">
                      <div className="text-xs font-semibold">Tỷ lệ đạt theo cấu hình</div>
                      <div className="grid gap-2 sm:grid-cols-2">
                        {runDetailQuery.data.configurations.map((cfg) => (
                          <div key={cfg.name} className="rounded border border-border p-2 text-xs">
                            <div className="font-medium">{cfg.name}</div>
                            <div className="text-muted-foreground">
                              Trials: {cfg.trials} · Pass rate:{' '}
                              {formatPercent(cfg.correctness.pass_rate)} · Chi phí TB:{' '}
                              {formatTenthsUsd(cfg.cost.avg_tenths_per_trial)}
                            </div>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}

                  <div className="space-y-1">
                    <div className="text-xs font-semibold">Danh sách Trials</div>
                    <div className="rounded-md border border-border overflow-x-auto">
                      <table className="w-full text-xs">
                        <thead className="bg-muted/50">
                          <tr>
                            <th className="text-left p-2">Task</th>
                            <th className="text-left p-2">Cấu hình</th>
                            <th className="text-left p-2">Trạng thái</th>
                            <th className="text-left p-2">Run ID</th>
                            <th className="text-left p-2">Chi phí</th>
                            <th className="text-right p-2">Broker Traces</th>
                          </tr>
                        </thead>
                        <tbody>
                          {runDetailQuery.data.trials.map((tr) => (
                            <tr key={tr.id} className="border-t border-border">
                              <td className="p-2">{tr.task_slug} (#{tr.repetition})</td>
                              <td className="p-2">{tr.configuration}</td>
                              <td className="p-2">
                                <Badge
                                  variant={
                                    tr.correctness_passed === true
                                      ? 'success'
                                      : tr.correctness_passed === false
                                        ? 'destructive'
                                        : 'secondary'
                                  }
                                >
                                  {tr.status}
                                </Badge>
                              </td>
                              <td className="p-2 font-mono">{tr.run_id || '—'}</td>
                              <td className="p-2 font-mono">
                                {formatTenthsUsd(tr.cost_tenths + tr.judge_cost_tenths)}
                              </td>
                              <td className="p-2 text-right">
                                {tr.run_id ? (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() => setTraceRunId(tr.run_id)}
                                  >
                                    Xem Broker Traces
                                  </Button>
                                ) : (
                                  '—'
                                )}
                              </td>
                            </tr>
                          ))}
                          {runDetailQuery.data.trials.length === 0 && (
                            <tr>
                              <td colSpan={6} className="p-3 text-center text-muted-foreground">
                                Chưa có trial nào được ghi nhận.
                              </td>
                            </tr>
                          )}
                        </tbody>
                      </table>
                    </div>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Broker Traces Panel */}
          {traceRunId && (
            <div className="rounded-md border border-border p-3 space-y-2">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-sm font-semibold">
                  Broker Traces cho Run: <span className="font-mono">{traceRunId}</span>
                </h3>
                <Button size="sm" variant="ghost" onClick={() => setTraceRunId('')}>
                  Đóng
                </Button>
              </div>
              {brokerTracesQuery.isLoading && (
                <p className="text-xs text-muted-foreground">Đang tải broker traces…</p>
              )}
              {brokerTracesQuery.error && (
                <QueryErrorBanner resource="broker-traces" error={brokerTracesQuery.error} />
              )}
              {brokerTracesQuery.data && (
                <div className="rounded-md border border-border overflow-x-auto">
                  <table className="w-full text-xs">
                    <thead className="bg-muted/50">
                      <tr>
                        <th className="text-left p-2">Phương thức</th>
                        <th className="text-left p-2">Host đích</th>
                        <th className="text-left p-2">HTTP</th>
                        <th className="text-left p-2">Thời gian (ms)</th>
                        <th className="text-left p-2">Chặn</th>
                        <th className="text-left p-2">Thời điểm</th>
                      </tr>
                    </thead>
                    <tbody>
                      {brokerTracesQuery.data.items.map((item) => (
                        <tr key={item.id} className="border-t border-border">
                          <td className="p-2 font-mono">{item.method}</td>
                          <td className="p-2 font-mono">{item.target_host}</td>
                          <td className="p-2">{item.status_code}</td>
                          <td className="p-2">{item.duration_ms}</td>
                          <td className="p-2">
                            <Badge variant={item.blocked ? 'destructive' : 'secondary'}>
                              {item.blocked ? 'Bị chặn' : 'Cho phép'}
                            </Badge>
                          </td>
                          <td className="p-2">{item.created_at}</td>
                        </tr>
                      ))}
                      {brokerTracesQuery.data.items.length === 0 && (
                        <tr>
                          <td colSpan={6} className="p-3 text-center text-muted-foreground">
                            Không có outbound broker trace nào cho run này.
                          </td>
                        </tr>
                      )}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 3: Promote Task */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Thăng hạng Task mẫu (Promote Task)</CardTitle>
          <CardDescription>
            Trích xuất run/trace thành task benchmark mới (yêu cầu repo_ref gắn commit SHA 40 ký tự hex).
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <form
            noValidate
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              promoteMut.mutate();
            }}
          >
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="promote-suite">Suite</Label>
                <select
                  id="promote-suite"
                  className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                  value={promoteSuite}
                  onChange={(e) => setPromoteSuite(e.target.value)}
                >
                  {suites.length === 0 ? (
                    <option value="regression">regression</option>
                  ) : (
                    suites.map((s) => (
                      <option key={s.slug} value={s.slug}>
                        {s.name} ({s.slug})
                      </option>
                    ))
                  )}
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="promote-task-slug">Task Slug *</Label>
                <Input
                  id="promote-task-slug"
                  placeholder="fix-auth-regression"
                  value={taskSlug}
                  onChange={(e) => setTaskSlug(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="promote-title">Tiêu đề</Label>
                <Input
                  id="promote-title"
                  placeholder="Kiểm tra hồi quy đăng nhập"
                  value={promoteTitle}
                  onChange={(e) => setPromoteTitle(e.target.value)}
                />
              </div>
              <div className="space-y-1 sm:col-span-2 lg:col-span-3">
                <Label htmlFor="promote-repo-ref">
                  Repo Ref * (&lt;forge&gt;:&lt;owner&gt;/&lt;repo&gt;@&lt;40-hex&gt;)
                </Label>
                <div className="flex gap-2">
                  <Input
                    id="promote-repo-ref"
                    placeholder={repoRefHint}
                    value={repoRef}
                    onChange={(e) => setRepoRef(e.target.value)}
                  />
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => setRepoRef(repoRefHint)}
                  >
                    Dùng gợi ý
                  </Button>
                </div>
              </div>
              <div className="space-y-1">
                <Label htmlFor="promote-wi-id">Work Item ID</Label>
                <Input
                  id="promote-wi-id"
                  placeholder="wi_..."
                  value={promoteWorkItemId}
                  onChange={(e) => setPromoteWorkItemId(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="promote-run-id">Run ID</Label>
                <Input
                  id="promote-run-id"
                  placeholder="run_..."
                  value={promoteRunId}
                  onChange={(e) => setPromoteRunId(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="promote-sr-id">Scorer Result ID</Label>
                <Input
                  id="promote-sr-id"
                  placeholder="sr_..."
                  value={promoteScorerResultId}
                  onChange={(e) => setPromoteScorerResultId(e.target.value)}
                />
              </div>
            </div>
            {promoteError && (
              <p role="alert" className="text-xs text-destructive">
                {promoteError}
              </p>
            )}
            <Button type="submit" disabled={promoteMut.isPending}>
              {promoteMut.isPending ? 'Đang tạo task…' : 'Promote Task'}
            </Button>
          </form>

          {promotedYaml !== null && (
            <div className="rounded-md border border-border bg-muted/30 p-3 space-y-2">
              <div className="text-xs font-semibold">YAML Task được tạo</div>
              {promotedCriteria && (
                <p className="text-xs text-muted-foreground">
                  Tiêu chí đề xuất: {promotedCriteria}
                </p>
              )}
              <pre className="whitespace-pre-wrap text-xs font-mono bg-background rounded border border-border p-2 overflow-x-auto">
                {promotedYaml}
              </pre>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 4: Candidate Diff Mode (F18) */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">So sánh 2 Benchmark Run (Candidate Diff — F18)</CardTitle>
          <CardDescription>
            Đối chiếu trạng thái, số trial và chi phí giữa 2 lần chạy benchmark bất kỳ.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-end gap-2">
            <div className="space-y-1">
              <Label htmlFor="diff-run-a" className="text-xs">Run A (Baseline)</Label>
              <Input
                id="diff-run-a"
                value={diffRunA}
                onChange={(e) => setDiffRunA(e.target.value)}
                placeholder="brun_…"
                className="h-8 w-44 text-xs font-mono"
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="diff-run-b" className="text-xs">Run B (Candidate)</Label>
              <Input
                id="diff-run-b"
                value={diffRunB}
                onChange={(e) => setDiffRunB(e.target.value)}
                placeholder="brun_…"
                className="h-8 w-44 text-xs font-mono"
              />
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!diffRunA.trim() || !diffRunB.trim()}
              onClick={() => setDiffFetchKey({ a: diffRunA.trim(), b: diffRunB.trim() })}
            >
              So sánh
            </Button>
          </div>
          {diffQueryA.data && diffQueryB.data ? (
            <div className="rounded-md border border-border overflow-x-auto">
              <table className="w-full text-xs">
                <thead className="bg-muted/50">
                  <tr>
                    <th className="text-left p-2">Chỉ số</th>
                    <th className="text-left p-2 font-mono">{diffQueryA.data.id}</th>
                    <th className="text-left p-2 font-mono">{diffQueryB.data.id}</th>
                    <th className="text-left p-2">Delta (B − A)</th>
                  </tr>
                </thead>
                <tbody>
                  <tr className="border-t border-border">
                    <td className="p-2">Trạng thái</td>
                    <td className="p-2">{diffQueryA.data.status}</td>
                    <td className="p-2">{diffQueryB.data.status}</td>
                    <td className="p-2">—</td>
                  </tr>
                  <tr className="border-t border-border">
                    <td className="p-2">Tổng chi phí (tenths)</td>
                    <td className="p-2 font-mono">{diffQueryA.data.cost.total_tenths}</td>
                    <td className="p-2 font-mono">{diffQueryB.data.cost.total_tenths}</td>
                    <td className="p-2 font-mono">
                      {diffQueryB.data.cost.total_tenths - diffQueryA.data.cost.total_tenths}
                    </td>
                  </tr>
                  <tr className="border-t border-border">
                    <td className="p-2">Số trial đã pass</td>
                    <td className="p-2 font-mono">{diffQueryA.data.counts?.passed ?? 0}</td>
                    <td className="p-2 font-mono">{diffQueryB.data.counts?.passed ?? 0}</td>
                    <td className="p-2 font-mono">
                      {(diffQueryB.data.counts?.passed ?? 0) - (diffQueryA.data.counts?.passed ?? 0)}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          ) : null}
        </CardContent>
      </Card>
    </div>
  );
}
