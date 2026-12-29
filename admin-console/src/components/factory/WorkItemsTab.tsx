import { type FormEvent, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  type FactoryDetail,
  type WorkItemState,
  cancelWorkItem,
  createWorkItem,
  formatTenthsUsd,
  getWorkItem,
  listWorkItemEvents,
  listWorkItemMessages,
  listWorkItems,
  sendWorkItemFollowup,
} from '~/api/factories';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { StageOutputInspector } from '~/components/StageOutputInspector';
import { emitToast } from '~/components/ToastHost';
import { WorkItemWatchdogPanel } from '~/components/factory/WorkItemWatchdogPanel';
import { WorkItemGovernancePanel } from '~/components/factory/WorkItemGovernancePanel';
import { LazyHistoryList } from '~/components/LazyHistoryList';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';

const WORK_ITEM_STATES: Array<{ value: WorkItemState; label: string }> = [
  { value: 'queued', label: 'Đang chờ (queued)' },
  { value: 'running', label: 'Đang chạy (running)' },
  { value: 'awaiting_gate', label: 'Chờ cổng duyệt (awaiting_gate)' },
  { value: 'awaiting_human', label: 'Chờ người duyệt (awaiting_human)' },
  { value: 'blocked', label: 'Bị chặn (blocked)' },
  { value: 'done', label: 'Hoàn thành (done)' },
  { value: 'cancelled', label: 'Đã hủy (cancelled)' },
  { value: 'failed', label: 'Thất bại (failed)' },
];

const WORK_ITEM_SOURCES: Array<{ value: string; label: string }> = [
  { value: 'api', label: 'API / Giao diện (api)' },
  { value: 'mcp', label: 'MCP (mcp)' },
  { value: 'github', label: 'GitHub (github)' },
  { value: 'linear', label: 'Linear (linear)' },
  { value: 'slack', label: 'Slack (slack)' },
  { value: 'webhook', label: 'Webhook (webhook)' },
  { value: 'automation', label: 'Tự động hóa (automation)' },
  { value: 'cron', label: 'Lịch chạy (cron)' },
  { value: 'self_improvement', label: 'Tự cải tiến (self_improvement)' },
  { value: 'benchmark', label: 'Benchmark (benchmark)' },
];

function stateBadgeVariant(
  state: string,
): 'default' | 'secondary' | 'destructive' | 'outline' | 'success' | 'warning' {
  switch (state) {
    case 'done':
      return 'success';
    case 'running':
      return 'default';
    case 'awaiting_gate':
    case 'awaiting_human':
    case 'blocked':
      return 'warning';
    case 'failed':
    case 'cancelled':
      return 'destructive';
    default:
      return 'secondary';
  }
}

function stateLabel(state: string): string {
  const found = WORK_ITEM_STATES.find((s) => s.value === state);
  return found ? found.label : state;
}

function isTerminalWorkItemState(state: string): boolean {
  return state === 'done' || state === 'cancelled' || state === 'failed';
}

function formatDateTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('vi-VN');
}

function summarizePayload(payload: Record<string, unknown> | undefined): string {
  if (!payload) return '';
  const entries = Object.entries(payload);
  if (entries.length === 0) return '';
  try {
    return JSON.stringify(payload);
  } catch {
    return String(payload);
  }
}

export function WorkItemsTab({ factory }: { factory: FactoryDetail }) {
  const queryClient = useQueryClient();

  const blueprintStages = factory.active?.summary?.blueprint?.stages ?? [];

  // Create form state
  const [title, setTitle] = useState('');
  const [body, setBody] = useState('');
  const [budgetUsd, setBudgetUsd] = useState('');
  const [startStage, setStartStage] = useState('');
  const [createError, setCreateError] = useState<string | null>(null);

  // List filter & selection state
  const [stateFilter, setStateFilter] = useState('');
  const [sourceFilter, setSourceFilter] = useState('');
  const [selectedId, setSelectedId] = useState<string | null>(null);

  // Follow-up & cancel state
  const [followupBody, setFollowupBody] = useState('');
  const [replyToMessageId, setReplyToMessageId] = useState('');
  const [followupBudgetUsd, setFollowupBudgetUsd] = useState('');
  const [followupError, setFollowupError] = useState<string | null>(null);

  const [cancelReason, setCancelReason] = useState('');
  const [confirmCancelOpen, setConfirmCancelOpen] = useState(false);

  const listQuery = useQuery({
    queryKey: ['factory-work-items', factory.id, stateFilter, sourceFilter],
    queryFn: () =>
      listWorkItems(factory.id, {
        state: stateFilter || undefined,
        source: sourceFilter || undefined,
      }),
  });

  const detailQuery = useQuery({
    queryKey: ['work-item', selectedId],
    queryFn: () => getWorkItem(selectedId!),
    enabled: Boolean(selectedId),
  });

  const eventsQuery = useQuery({
    queryKey: ['work-item-events', selectedId],
    queryFn: () => listWorkItemEvents(selectedId!),
    enabled: Boolean(selectedId),
  });

  const messagesQuery = useQuery({
    queryKey: ['work-item-messages', selectedId],
    queryFn: () => listWorkItemMessages(selectedId!),
    enabled: Boolean(selectedId),
  });

  const createMutation = useMutation({
    mutationFn: async () => {
      const trimmedTitle = title.trim();
      const trimmedBody = body.trim();
      if (!trimmedTitle) {
        throw new Error('Vui lòng nhập tiêu đề công việc.');
      }
      if (!trimmedBody) {
        throw new Error('Vui lòng nhập nội dung yêu cầu.');
      }
      const parsedBudget = budgetUsd.trim() ? Number(budgetUsd.trim()) : undefined;
      if (parsedBudget !== undefined && (!Number.isFinite(parsedBudget) || parsedBudget <= 0)) {
        throw new Error('Ngân sách (USD) phải là số dương.');
      }
      return createWorkItem(factory.id, {
        title: trimmedTitle,
        body: trimmedBody,
        budget_usd: parsedBudget,
        start_stage: startStage.trim() || undefined,
      });
    },
    onSuccess: (created) => {
      setCreateError(null);
      setTitle('');
      setBody('');
      setBudgetUsd('');
      setStartStage('');
      setSelectedId(created.id);
      emitToast(`Đã tạo công việc ${created.id}.`, 'success');
      void queryClient.invalidateQueries({ queryKey: ['factory-work-items', factory.id] });
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setCreateError(msg);
      emitToast(`Không thể tạo công việc: ${msg}`, 'error');
    },
  });

  const followupMutation = useMutation({
    mutationFn: async () => {
      if (!selectedId) throw new Error('Chưa chọn công việc.');
      const trimmed = followupBody.trim();
      if (!trimmed) throw new Error('Vui lòng nhập nội dung phản hồi.');
      const parsedBudget = followupBudgetUsd.trim()
        ? Number(followupBudgetUsd.trim())
        : undefined;
      if (parsedBudget !== undefined && (!Number.isFinite(parsedBudget) || parsedBudget <= 0)) {
        throw new Error('Ngân sách bổ sung (USD) phải là số dương.');
      }
      return sendWorkItemFollowup(selectedId, {
        body: trimmed,
        reply_to_message_id: replyToMessageId.trim() || undefined,
        budget_usd: parsedBudget,
      });
    },
    onSuccess: () => {
      setFollowupError(null);
      setFollowupBody('');
      setReplyToMessageId('');
      setFollowupBudgetUsd('');
      emitToast('Đã gửi phản hồi cho công việc.', 'success');
      void queryClient.invalidateQueries({ queryKey: ['work-item', selectedId] });
      void queryClient.invalidateQueries({ queryKey: ['work-item-events', selectedId] });
      void queryClient.invalidateQueries({ queryKey: ['work-item-messages', selectedId] });
      void queryClient.invalidateQueries({ queryKey: ['factory-work-items', factory.id] });
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setFollowupError(msg);
      emitToast(`Gửi phản hồi thất bại: ${msg}`, 'error');
    },
  });

  const cancelMutation = useMutation({
    mutationFn: async () => {
      if (!selectedId) throw new Error('Chưa chọn công việc.');
      return cancelWorkItem(selectedId, cancelReason.trim() || undefined);
    },
    onSuccess: () => {
      setConfirmCancelOpen(false);
      setCancelReason('');
      emitToast('Đã hủy công việc.', 'success');
      void queryClient.invalidateQueries({ queryKey: ['work-item', selectedId] });
      void queryClient.invalidateQueries({ queryKey: ['work-item-events', selectedId] });
      void queryClient.invalidateQueries({ queryKey: ['factory-work-items', factory.id] });
    },
    onError: (err) => {
      setConfirmCancelOpen(false);
      const msg = err instanceof Error ? err.message : String(err);
      emitToast(`Không thể hủy công việc: ${msg}`, 'error');
    },
  });

  const handleCreateSubmit = (e: FormEvent) => {
    e.preventDefault();
    createMutation.mutate();
  };

  const handleFollowupSubmit = (e: FormEvent) => {
    e.preventDefault();
    followupMutation.mutate();
  };

  const items = listQuery.data?.items ?? [];
  const detail = detailQuery.data;
  const events = eventsQuery.data?.items ?? [];
  const messages = messagesQuery.data?.items ?? [];

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="pb-3">
          <CardTitle className="text-lg">Tạo Công việc mới</CardTitle>
          <CardDescription>
            Khởi tạo Work Item mới từ yêu cầu đầu vào để Foreman điều phối qua blueprint của nhà máy.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleCreateSubmit} className="space-y-4">
            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="md:col-span-2 space-y-1.5">
                <Label htmlFor="wi-title">Tiêu đề công việc</Label>
                <Input
                  id="wi-title"
                  placeholder="VD: Bổ sung kiểm thử cho API thanh toán"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="wi-budget">Ngân sách (USD)</Label>
                <Input
                  id="wi-budget"
                  type="number"
                  step="0.01"
                  min="0"
                  placeholder="VD: 5.00"
                  value={budgetUsd}
                  onChange={(e) => setBudgetUsd(e.target.value)}
                />
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="md:col-span-2 space-y-1.5">
                <Label htmlFor="wi-body">Nội dung / Yêu cầu chi tiết</Label>
                <textarea
                  id="wi-body"
                  rows={3}
                  className="flex w-full rounded-md border border-border bg-background px-3 py-2 text-sm placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2"
                  placeholder="Mô tả chi tiết ngữ cảnh, phạm vi thay đổi và tiêu chí nghiệm thu..."
                  value={body}
                  onChange={(e) => setBody(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="wi-start-stage">Giai đoạn bắt đầu (tùy chọn)</Label>
                {blueprintStages.length > 0 ? (
                  <select
                    id="wi-start-stage"
                    aria-label="Giai đoạn bắt đầu"
                    className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    value={startStage}
                    onChange={(e) => setStartStage(e.target.value)}
                  >
                    <option value="">Mặc định (theo blueprint)</option>
                    {blueprintStages.map((stage) => (
                      <option key={stage} value={stage}>
                        {stage}
                      </option>
                    ))}
                  </select>
                ) : (
                  <Input
                    id="wi-start-stage"
                    placeholder="VD: spec (tùy chọn)"
                    value={startStage}
                    onChange={(e) => setStartStage(e.target.value)}
                  />
                )}
              </div>
            </div>

            {createError ? (
              <p role="alert" className="text-sm text-destructive">
                {createError}
              </p>
            ) : null}

            <div className="flex items-center gap-3">
              <Button type="submit" disabled={createMutation.isPending}>
                {createMutation.isPending ? 'Đang tạo…' : 'Tạo công việc'}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-6 items-start">
        <Card className={selectedId ? 'lg:col-span-5' : 'lg:col-span-12'}>
          <CardHeader className="pb-3">
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <div>
                <CardTitle className="text-lg">Danh sách Công việc</CardTitle>
                <CardDescription>
                  Lọc theo trạng thái hoặc nguồn phát sinh công việc.
                </CardDescription>
              </div>
              <div className="flex items-center gap-2">
                <DelayedLoadingStatus loading={listQuery.isFetching} label="Đang tải…" />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void listQuery.refetch()}
                >
                  Làm mới
                </Button>
              </div>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-3">
              <div className="space-y-1">
                <Label htmlFor="wi-filter-state" className="text-xs text-muted-foreground">
                  Trạng thái
                </Label>
                <select
                  id="wi-filter-state"
                  aria-label="Lọc theo trạng thái"
                  className="flex h-9 w-full rounded-md border border-border bg-background px-2.5 text-sm"
                  value={stateFilter}
                  onChange={(e) => setStateFilter(e.target.value)}
                >
                  <option value="">Tất cả trạng thái</option>
                  {WORK_ITEM_STATES.map((s) => (
                    <option key={s.value} value={s.value}>
                      {s.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="wi-filter-source" className="text-xs text-muted-foreground">
                  Nguồn
                </Label>
                <select
                  id="wi-filter-source"
                  aria-label="Lọc theo nguồn"
                  className="flex h-9 w-full rounded-md border border-border bg-background px-2.5 text-sm"
                  value={sourceFilter}
                  onChange={(e) => setSourceFilter(e.target.value)}
                >
                  <option value="">Tất cả nguồn</option>
                  {WORK_ITEM_SOURCES.map((src) => (
                    <option key={src.value} value={src.value}>
                      {src.label}
                    </option>
                  ))}
                </select>
              </div>
            </div>
          </CardHeader>
          <CardContent>
            {listQuery.error ? (
              <QueryErrorBanner resource="danh sách công việc" error={listQuery.error} />
            ) : listQuery.isLoading ? (
              <p className="text-sm text-muted-foreground">Đang tải danh sách công việc…</p>
            ) : items.length === 0 ? (
              <EmptyState
                message="Chưa có công việc nào."
                hint="Hãy tạo công việc mới ở biểu mẫu phía trên hoặc điều chỉnh bộ lọc."
              />
            ) : (
              <div className="divide-y divide-border rounded-md border border-border">
                {items.map((wi) => {
                  const isSelected = wi.id === selectedId;
                  return (
                    <button
                      key={wi.id}
                      type="button"
                      onClick={() => setSelectedId(wi.id)}
                      className={`w-full text-left px-3 py-3 transition-colors hover:bg-muted/50 flex items-start justify-between gap-3 ${
                        isSelected ? 'bg-muted' : 'bg-background'
                      }`}
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="font-medium text-sm truncate">{wi.title}</div>
                        <div className="text-xs text-muted-foreground flex items-center gap-2 flex-wrap">
                          <code>{wi.id}</code>
                          <span>•</span>
                          <span>Nguồn: {wi.source}</span>
                          {wi.current_stage ? (
                            <>
                              <span>•</span>
                              <span>Giai đoạn: {wi.current_stage}</span>
                            </>
                          ) : null}
                        </div>
                      </div>
                      <Badge variant={stateBadgeVariant(wi.state)} className="shrink-0">
                        {stateLabel(wi.state)}
                      </Badge>
                    </button>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>

        {selectedId ? (
          <Card className="lg:col-span-7">
            <CardHeader className="pb-3">
              <div className="flex items-start justify-between gap-3 flex-wrap">
                <div className="space-y-1">
                  <div className="flex items-center gap-2 flex-wrap">
                    <CardTitle className="text-lg">
                      {detail?.title ?? `Chi tiết công việc ${selectedId}`}
                    </CardTitle>
                    {detail ? (
                      <Badge variant={stateBadgeVariant(detail.state)}>
                        {stateLabel(detail.state)}
                      </Badge>
                    ) : null}
                  </div>
                  <CardDescription>
                    <code>{selectedId}</code>
                    {detail ? ` • Tạo lúc ${formatDateTime(detail.created_at)}` : ''}
                  </CardDescription>
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => setSelectedId(null)}
                >
                  Đóng chi tiết
                </Button>
              </div>
            </CardHeader>

            <CardContent className="space-y-6">
              {detailQuery.isLoading ? (
                <p className="text-sm text-muted-foreground">Đang tải chi tiết công việc…</p>
              ) : detailQuery.error ? (
                <QueryErrorBanner resource="chi tiết công việc" error={detailQuery.error} />
              ) : detail ? (
                <>
                  <div className="rounded-md border border-border bg-muted/30 p-3 text-sm whitespace-pre-wrap">
                    {detail.body}
                  </div>

                  <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 text-sm">
                    <div className="rounded-md border border-border p-2.5">
                      <div className="text-xs text-muted-foreground">Giai đoạn hiện tại</div>
                      <div className="font-medium mt-0.5">{detail.current_stage ?? '—'}</div>
                    </div>
                    <div className="rounded-md border border-border p-2.5">
                      <div className="text-xs text-muted-foreground">Giới hạn ngân sách</div>
                      <div className="font-medium mt-0.5">
                        {formatTenthsUsd(detail.budget_limit_tenths)}
                      </div>
                    </div>
                    <div className="rounded-md border border-border p-2.5">
                      <div className="text-xs text-muted-foreground">Nguồn</div>
                      <div className="font-medium mt-0.5">{detail.source}</div>
                    </div>
                    <div className="rounded-md border border-border p-2.5">
                      <div className="text-xs text-muted-foreground">Snapshot</div>
                      <div className="font-mono text-xs mt-1 truncate" title={detail.definition_snapshot_id}>
                        {detail.definition_snapshot_id}
                      </div>
                    </div>
                  </div>

                  <WorkItemWatchdogPanel workItemId={detail.id} />

                  {detail.active_stage_run ? (
                    <div className="rounded-md border border-border p-3 space-y-1.5">
                      <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                        Stage Run đang hoạt động
                      </div>
                      <div className="text-sm flex flex-wrap gap-x-4 gap-y-1">
                        <span>
                          Giai đoạn: <strong>{detail.active_stage_run.stage}</strong>
                        </span>
                        <span>
                          Worker: <strong>{detail.active_stage_run.worker}</strong>
                        </span>
                        <span>
                          Trạng thái: <strong>{detail.active_stage_run.state}</strong>
                        </span>
                        <span>
                          Lần thử: <strong>#{detail.active_stage_run.attempt}</strong>
                        </span>
                        <span>
                          Run ID: <code>{detail.active_stage_run.run_id}</code>
                        </span>
                      </div>
                      {detail.active_stage_run.error_message ? (
                        <p className="text-xs text-destructive">
                          {detail.active_stage_run.error_message}
                        </p>
                      ) : null}
                      {detail.active_stage_run.output_text || detail.active_stage_run.output_json ? (
                        <StageOutputInspector
                          stageName={detail.active_stage_run.stage}
                          output={detail.active_stage_run.output_json ?? detail.active_stage_run.output_text}
                        />
                      ) : null}
                    </div>
                  ) : null}

                  {detail.open_gates && detail.open_gates.length > 0 ? (
                    <div className="space-y-2">
                      <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                        Cổng phê duyệt đang mở ({detail.open_gates.length})
                      </div>
                      <div className="space-y-2">
                        {detail.open_gates.map((gate) => (
                          <div
                            key={gate.id}
                            className="rounded-md border border-border bg-muted/20 p-3 text-sm space-y-1"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-medium">
                                {gate.stage} / {gate.gate}
                              </span>
                              <Badge variant="warning">{gate.decision}</Badge>
                            </div>
                            <p className="text-xs text-muted-foreground">{gate.prompt}</p>
                            <div className="text-xs text-muted-foreground">
                              Đầu ra hợp lệ: <code>{gate.outputs}</code> • Mở bởi {gate.opened_by}
                            </div>
                          </div>
                        ))}
                      </div>
                    </div>
                  ) : null}

                  {/* Cancel action */}
                  {!isTerminalWorkItemState(detail.state) ? (
                    <div className="rounded-md border border-border p-3 flex flex-col sm:flex-row sm:items-end gap-3 justify-between">
                      <div className="flex-1 space-y-1">
                        <Label htmlFor="wi-cancel-reason" className="text-xs">
                          Lý do hủy công việc (tùy chọn)
                        </Label>
                        <Input
                          id="wi-cancel-reason"
                          placeholder="VD: Không còn cần thiết hoặc đổi yêu cầu"
                          value={cancelReason}
                          onChange={(e) => setCancelReason(e.target.value)}
                        />
                      </div>
                      <Button
                        type="button"
                        variant="destructive"
                        size="sm"
                        disabled={cancelMutation.isPending}
                        onClick={() => setConfirmCancelOpen(true)}
                      >
                        Hủy công việc
                      </Button>
                    </div>
                  ) : null}

                  {/* Foreman messages thread */}
                  <div className="space-y-2">
                    <h4 className="text-sm font-semibold">Hội thoại Foreman ({messages.length})</h4>
                    {messagesQuery.error ? (
                      <QueryErrorBanner resource="tin nhắn Foreman" error={messagesQuery.error} />
                    ) : messages.length === 0 ? (
                      <p className="text-xs text-muted-foreground">Chưa có tin nhắn nào.</p>
                    ) : (
                      <div className="space-y-2 max-h-64 overflow-y-auto pr-1">
                        {messages.map((msg) => (
                          <div
                            key={msg.id}
                            className="rounded-md border border-border p-3 text-sm space-y-1"
                          >
                            <div className="flex items-center justify-between gap-2 flex-wrap">
                              <div className="flex items-center gap-2 text-xs">
                                <Badge variant="outline">{msg.role}</Badge>
                                <span className="font-medium">
                                  {msg.actor_type}:{msg.actor_id}
                                </span>
                                <span className="text-muted-foreground">({msg.message_kind})</span>
                              </div>
                              <div className="flex items-center gap-2">
                                <span className="text-xs text-muted-foreground">
                                  {formatDateTime(msg.created_at)}
                                </span>
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="sm"
                                  className="h-6 px-2 text-xs"
                                  onClick={() => setReplyToMessageId(String(msg.id))}
                                >
                                  Trả lời #{msg.id}
                                </Button>
                              </div>
                            </div>
                            <p className="whitespace-pre-wrap text-sm">{msg.body}</p>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>

                  {/* Waves 6 & 7: Privacy, Trust Tier, Dependencies & Budget Resume */}
                  <WorkItemGovernancePanel workItemId={detail.id} />

                  {/* Follow-up form */}
                  <form
                    onSubmit={handleFollowupSubmit}
                    className="rounded-md border border-border p-3 space-y-3"
                  >
                    <div className="text-sm font-semibold">Gửi phản hồi / Follow-up</div>
                    <div className="space-y-1.5">
                      <Label htmlFor="wi-followup-body" className="text-xs">
                        Nội dung phản hồi
                      </Label>
                      <textarea
                        id="wi-followup-body"
                        rows={2}
                        className="flex w-full rounded-md border border-border bg-background px-3 py-2 text-sm placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        placeholder="Nhập chỉ dẫn bổ sung hoặc câu trả lời cho Foreman..."
                        value={followupBody}
                        onChange={(e) => setFollowupBody(e.target.value)}
                      />
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div className="space-y-1">
                        <Label htmlFor="wi-reply-to" className="text-xs">
                          ID tin nhắn trả lời (tùy chọn)
                        </Label>
                        <Input
                          id="wi-reply-to"
                          placeholder="VD: 12"
                          value={replyToMessageId}
                          onChange={(e) => setReplyToMessageId(e.target.value)}
                        />
                      </div>
                      <div className="space-y-1">
                        <Label htmlFor="wi-followup-budget" className="text-xs">
                          Ngân sách mới USD (tùy chọn)
                        </Label>
                        <Input
                          id="wi-followup-budget"
                          type="number"
                          step="0.01"
                          min="0"
                          placeholder="VD: 10.00"
                          value={followupBudgetUsd}
                          onChange={(e) => setFollowupBudgetUsd(e.target.value)}
                        />
                      </div>
                    </div>
                    {followupError ? (
                      <p role="alert" className="text-xs text-destructive">
                        {followupError}
                      </p>
                    ) : null}
                    <Button type="submit" size="sm" disabled={followupMutation.isPending}>
                      {followupMutation.isPending ? 'Đang gửi…' : 'Gửi phản hồi'}
                    </Button>
                  </form>

                  {/* Events timeline */}
                  <div className="space-y-2">
                    <h4 className="text-sm font-semibold">
                      Dòng thời gian sự kiện ({events.length})
                    </h4>
                    {eventsQuery.error ? (
                      <QueryErrorBanner resource="dòng thời gian sự kiện" error={eventsQuery.error} />
                    ) : events.length === 0 ? (
                      <p className="text-xs text-muted-foreground">Chưa ghi nhận sự kiện nào.</p>
                    ) : (
                      <div className="max-h-80 overflow-y-auto pr-1">
                        <LazyHistoryList
                          items={events}
                          initialCount={15}
                          step={15}
                          keyExtractor={(ev) => String(ev.seq)}
                          renderItem={(ev) => (
                            <div className="rounded-md border border-border p-3 text-xs space-y-1.5">
                              <div className="flex items-center justify-between gap-2 flex-wrap">
                                <div className="flex items-center gap-2">
                                  <Badge variant="secondary">#{ev.seq}</Badge>
                                  <span className="font-mono font-semibold">{ev.type}</span>
                                  <span className="text-muted-foreground">
                                    {ev.actor_type}:{ev.actor_id}
                                  </span>
                                </div>
                                <span className="text-muted-foreground">
                                  {formatDateTime(ev.occurred_at)}
                                </span>
                              </div>

                              {summarizePayload(ev.payload) ? (
                                <StageOutputInspector stageName={ev.type} output={ev.payload} />
                              ) : null}

                              {ev.decision ? (
                                <div className="rounded border border-border bg-muted/30 p-2 space-y-1">
                                  <div className="font-semibold">
                                    Bằng chứng quyết định: {ev.decision.kind} ({ev.decision.method})
                                  </div>
                                  <p className="text-muted-foreground">{ev.decision.rationale}</p>
                                  <div className="flex flex-wrap gap-3 text-muted-foreground">
                                    {ev.decision.worker ? (
                                      <span>Worker: {ev.decision.worker}</span>
                                    ) : null}
                                    {ev.decision.model ? (
                                      <span>Model: {ev.decision.model}</span>
                                    ) : null}
                                    {ev.decision.confidence !== null &&
                                    ev.decision.confidence !== undefined ? (
                                      <span>Độ tin cậy: {ev.decision.confidence}</span>
                                    ) : null}
                                  </div>
                                </div>
                              ) : null}
                            </div>
                          )}
                        />
                      </div>
                    )}
                  </div>
                </>
              ) : null}
            </CardContent>
          </Card>
        ) : null}
      </div>

      <ConfirmDialog
        open={confirmCancelOpen}
        title="Xác nhận hủy công việc"
        description={`Bạn có chắc chắn muốn hủy công việc ${selectedId ?? ''}? Các stage run và cổng phê duyệt đang mở sẽ bị hủy.`}
        confirmLabel="Xác nhận hủy"
        cancelLabel="Đóng"
        destructive
        onConfirm={() => cancelMutation.mutate()}
        onCancel={() => setConfirmCancelOpen(false)}
      />
    </div>
  );
}
