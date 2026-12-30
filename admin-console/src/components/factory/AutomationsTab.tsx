import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fireAutomation,
  listFactoryAutomations,
  listFactoryIntegrations,
  listIntegrationDeliveries,
  publishAutomation,
  type FactoryAutomationDTO,
  type FactoryDetail,
  type FireAutomationResponse,
} from '~/api/factories';
import { previewAutomationCalendar } from '~/api/ops_extras';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';

export interface AutomationsTabProps {
  factory: FactoryDetail;
}

const DELIVERY_KEY_REGEX = /^[A-Za-z0-9_.:-]{1,128}$/;

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function getFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) return [];
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => !el.hasAttribute('disabled') && el.getAttribute('aria-hidden') !== 'true',
  );
}

function generateDeliveryKey(): string {
  const rand = Math.random().toString(36).slice(2, 8);
  return `manual-${Date.now()}-${rand}`;
}

function statusBadgeVariant(status: string | null | undefined): 'default' | 'secondary' | 'destructive' | 'outline' | 'success' | 'warning' {
  switch (status) {
    case 'published':
    case 'ok':
    case 'available':
      return 'success';
    case 'unpublished':
    case 'paused_connection':
    case 'planned':
      return 'warning';
    case 'failed':
    case 'error':
      return 'destructive';
    case 'disabled':
      return 'secondary';
    default:
      return 'outline';
  }
}

export function AutomationsTab({ factory }: AutomationsTabProps) {
  const qc = useQueryClient();

  // --- Queries ---
  const automationsQuery = useQuery({
    queryKey: ['factory-automations', factory.id],
    queryFn: () => listFactoryAutomations(factory.id),
    enabled: factory.id !== '',
  });

  const integrationsQuery = useQuery({
    queryKey: ['factory-integrations', factory.id],
    queryFn: () => listFactoryIntegrations(factory.id),
    enabled: factory.id !== '',
  });

  const [sourceFilter, setSourceFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [includePayload, setIncludePayload] = useState(false);

  const deliveriesQuery = useQuery({
    queryKey: [
      'factory-integration-deliveries',
      factory.id,
      sourceFilter,
      statusFilter,
      includePayload,
    ],
    queryFn: () =>
      listIntegrationDeliveries(factory.id, {
        source: sourceFilter.trim() || undefined,
        status: statusFilter.trim() || undefined,
        include_payload: includePayload,
      }),
    enabled: factory.id !== '',
  });

  // --- Publish ---
  const publishMut = useMutation({
    mutationFn: (automationId: string) => publishAutomation(factory.id, automationId),
    onSuccess: (res) => {
      emitToast(`Đã xuất bản automation ${res.automation_id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['factory-automations', factory.id] });
    },
    onError: (err) => {
      emitToast(
        `Không thể xuất bản automation: ${err instanceof Error ? err.message : String(err)}`,
        'error',
      );
    },
  });

  // --- Fire panel state ---
  const [firingTarget, setFiringTarget] = useState<FactoryAutomationDTO | null>(null);
  const [deliveryKey, setDeliveryKey] = useState('');
  const [fireMode, setFireMode] = useState<'live' | 'test'>('live');
  const [useLastDelivery, setUseLastDelivery] = useState(false);
  const [samplePayloadText, setSamplePayloadText] = useState('{}');
  const [skipWaits, setSkipWaits] = useState(false);
  const [resumeFromStage, setResumeFromStage] = useState('');
  const [fireError, setFireError] = useState<string | null>(null);
  const [fireResult, setFireResult] = useState<FireAutomationResponse | null>(null);
  const fireDialogRef = useRef<HTMLDivElement>(null);
  const firePreviousFocusRef = useRef<HTMLElement | null>(null);
  const fireWasOpenRef = useRef(false);
  const isFireOpen = Boolean(firingTarget);

  useEffect(() => {
    const wasOpen = fireWasOpenRef.current;
    fireWasOpenRef.current = isFireOpen;
    if (isFireOpen && !wasOpen) {
      firePreviousFocusRef.current = document.activeElement as HTMLElement | null;
      const focusables = getFocusableElements(fireDialogRef.current);
      if (focusables.length > 0) {
        focusables[0].focus();
      } else {
        fireDialogRef.current?.focus();
      }
    } else if (!isFireOpen && wasOpen) {
      if (firePreviousFocusRef.current?.isConnected) {
        firePreviousFocusRef.current.focus();
      }
      firePreviousFocusRef.current = null;
    }
  }, [isFireOpen]);

  useEffect(() => {
    return () => {
      if (fireWasOpenRef.current && firePreviousFocusRef.current?.isConnected) {
        firePreviousFocusRef.current.focus();
        firePreviousFocusRef.current = null;
        fireWasOpenRef.current = false;
      }
    };
  }, []);

  const openFirePanel = (auto: FactoryAutomationDTO) => {
    setFiringTarget(auto);
    setDeliveryKey(generateDeliveryKey());
    setFireMode('live');
    setUseLastDelivery(false);
    setSamplePayloadText('{}');
    setSkipWaits(false);
    setResumeFromStage('');
    setFireError(null);
    setFireResult(null);
  };

  const fireMut = useMutation({
    mutationFn: () => {
      if (!firingTarget) {
        throw new Error('Chưa chọn automation cần kích hoạt.');
      }
      const trimmedKey = deliveryKey.trim();
      if (!DELIVERY_KEY_REGEX.test(trimmedKey)) {
        throw new Error(
          'delivery_key không hợp lệ (chỉ gồm A-Z, a-z, 0-9, _, ., :, -, tối đa 128 ký tự).',
        );
      }
      let parsedSample: Record<string, unknown> | undefined;
      const trimmedPayload = samplePayloadText.trim();
      if (!useLastDelivery && trimmedPayload !== '') {
        try {
          const parsed = JSON.parse(trimmedPayload) as unknown;
          if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
            throw new Error('sample_payload phải là một JSON object.');
          }
          parsedSample = parsed as Record<string, unknown>;
        } catch (e) {
          throw new Error(
            e instanceof Error ? `sample_payload JSON không hợp lệ: ${e.message}` : 'JSON không hợp lệ.',
            { cause: e },
          );
        }
      }
      return fireAutomation(factory.id, firingTarget.automation_id, {
        delivery_key: trimmedKey,
        mode: fireMode,
        use_last_delivery: useLastDelivery,
        sample_payload: parsedSample,
        skip_waits: skipWaits,
        resume_from_stage: resumeFromStage.trim() || undefined,
      });
    },
    onSuccess: (res) => {
      setFireError(null);
      setFireResult(res);
      emitToast(`Đã kích hoạt automation (${res.fired} work item)`, 'success');
      void qc.invalidateQueries({ queryKey: ['factory-automations', factory.id] });
      void qc.invalidateQueries({ queryKey: ['factory-integration-deliveries', factory.id] });
    },
    onError: (err) => {
      setFireError(err instanceof Error ? err.message : String(err));
    },
  });

  const automations = automationsQuery.data?.items ?? [];
  const [cronExpr, setCronExpr] = useState('0 9 * * 1-5');
  const [cronCount, setCronCount] = useState('5');
  const [cronSpread, setCronSpread] = useState('60');
  const [calendarRuns, setCalendarRuns] = useState<string[] | null>(null);
  const [calendarError, setCalendarError] = useState<string | null>(null);
  const calendarMut = useMutation({
    mutationFn: () =>
      previewAutomationCalendar({
        expr: cronExpr.trim(),
        id: factory.id,
        count: Number(cronCount) || 5,
        spread_sec: Number(cronSpread) || 0,
      }),
    onSuccess: (res) => {
      setCalendarError(null);
      setCalendarRuns(res.runs);
    },
    onError: (err) => {
      setCalendarRuns(null);
      setCalendarError(err instanceof Error ? err.message : String(err));
    },
  });
  const integrations = integrationsQuery.data?.items ?? [];
  const deliveries = deliveriesQuery.data?.items ?? [];
  const customWebhooks = integrations.find((i) => i.custom_webhooks && i.custom_webhooks.length > 0)?.custom_webhooks ?? [];

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h2 className="text-lg font-semibold">Tự động hóa &amp; Tích hợp (F19)</h2>
          <p className="text-sm text-muted-foreground">
            Quản lý automations được material hóa từ định nghĩa, xuất bản/kích hoạt thủ công và theo dõi webhook deliveries.
          </p>
        </div>
        <DelayedLoadingStatus
          loading={
            automationsQuery.isLoading || integrationsQuery.isLoading || deliveriesQuery.isLoading
          }
          label="Đang tải tự động hóa…"
        />
      </div>

      {automationsQuery.error && (
        <QueryErrorBanner resource="automations" error={automationsQuery.error} />
      )}
      {integrationsQuery.error && (
        <QueryErrorBanner resource="integrations" error={integrationsQuery.error} />
      )}
      {deliveriesQuery.error && (
        <QueryErrorBanner resource="deliveries" error={deliveriesQuery.error} />
      )}

      {/* Section 1: Automations */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Danh sách Automations</CardTitle>
          <CardDescription>
            Xuất bản automation chưa công bố hoặc kích hoạt thủ công ở chế độ live/test.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {automations.length === 0 && !automationsQuery.isLoading ? (
            <EmptyState
              message="Chưa có automation nào."
              hint="Khai báo automations/<name>/automation.md rồi Áp dụng trong tab Định nghĩa."
            />
          ) : (
            <div className="rounded-md border border-border overflow-x-auto">
              <table className="w-full text-xs">
                <thead className="bg-muted/50">
                  <tr>
                    <th className="text-left p-2">Automation</th>
                    <th className="text-left p-2">Trigger</th>
                    <th className="text-left p-2">Đích</th>
                    <th className="text-left p-2">Trạng thái</th>
                    <th className="text-left p-2">Lịch / Lần chạy</th>
                    <th className="text-right p-2">Hành động</th>
                  </tr>
                </thead>
                <tbody>
                  {automations.map((a) => {
                    const needsPublish = a.last_status === 'unpublished' || !a.enabled;
                    return (
                      <tr key={a.automation_id} className="border-t border-border">
                        <td className="p-2">
                          <div className="font-medium">{a.display_name || a.name}</div>
                          <div className="font-mono text-muted-foreground">
                            {a.name} ({a.automation_id})
                          </div>
                          {a.skip_reason && (
                            <div className="text-destructive mt-0.5">
                              Bỏ qua: {a.skip_reason}
                            </div>
                          )}
                        </td>
                        <td className="p-2 font-mono">
                          {a.trigger_kind === 'db_change' ? (
                            <Badge variant="outline">db_change</Badge>
                          ) : (
                            a.trigger_kind
                          )}
                        </td>
                        <td className="p-2">
                          {a.target_worker || '—'}
                          {a.target_stage ? ` → ${a.target_stage}` : ''}
                        </td>
                        <td className="p-2 space-x-1">
                          <Badge variant={a.enabled ? 'success' : 'secondary'}>
                            {a.enabled ? 'Đang bật' : 'Đang tắt'}
                          </Badge>
                          {a.last_status && (
                            <Badge variant={statusBadgeVariant(a.last_status)}>
                              {a.last_status}
                            </Badge>
                          )}
                          {a.paused_connection && (
                            <Badge variant="warning">paused_connection</Badge>
                          )}
                        </td>
                        <td className="p-2 text-muted-foreground">
                          {a.next_due_at && <div>Kế tiếp: {a.next_due_at}</div>}
                          {a.last_fired_at && <div>Gần nhất: {a.last_fired_at}</div>}
                          {!a.next_due_at && !a.last_fired_at && '—'}
                        </td>
                        <td className="p-2 text-right space-x-2 whitespace-nowrap">
                          {needsPublish && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={publishMut.isPending}
                              onClick={() => publishMut.mutate(a.automation_id)}
                            >
                              Xuất bản
                            </Button>
                          )}
                          <Button
                            size="sm"
                            disabled={!a.enabled}
                            onClick={() => openFirePanel(a)}
                          >
                            Kích hoạt
                          </Button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {/* Fire Automation Modal/Panel */}
          {firingTarget && (
            <div
              ref={fireDialogRef}
              role="dialog"
              aria-label={`Kích hoạt ${firingTarget.display_name || firingTarget.name}`}
              tabIndex={-1}
              className="rounded-md border border-border bg-muted/30 p-4 space-y-3"
              onKeyDown={(e) => {
                if (e.key === 'Escape') {
                  e.preventDefault();
                  e.stopPropagation();
                  setFiringTarget(null);
                  return;
                }
                if (e.key === 'Tab') {
                  const focusables = getFocusableElements(fireDialogRef.current);
                  e.preventDefault();
                  if (focusables.length === 0) {
                    fireDialogRef.current?.focus();
                  } else if (focusables.length === 1) {
                    focusables[0].focus();
                  } else {
                    const active = document.activeElement as HTMLElement | null;
                    const idx = active ? focusables.indexOf(active) : -1;
                    if (e.shiftKey) {
                      const prev = idx <= 0 ? focusables[focusables.length - 1] : focusables[idx - 1];
                      prev.focus();
                    } else {
                      const next = idx === -1 || idx >= focusables.length - 1 ? focusables[0] : focusables[idx + 1];
                      next.focus();
                    }
                  }
                }
              }}
            >
              <div className="flex items-center justify-between gap-2">
                <div>
                  <h3 className="text-sm font-semibold">
                    Kích hoạt Automation: {firingTarget.display_name || firingTarget.name}
                  </h3>
                  <p className="text-xs text-muted-foreground font-mono">
                    {firingTarget.automation_id}
                  </p>
                </div>
                <Button size="sm" variant="ghost" onClick={() => setFiringTarget(null)}>
                  Đóng
                </Button>
              </div>

              <form
                noValidate
                className="space-y-3"
                onSubmit={(e) => {
                  e.preventDefault();
                  fireMut.mutate();
                }}
              >
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  <div className="space-y-1 sm:col-span-2">
                    <Label htmlFor="fire-delivery-key">Delivery Key *</Label>
                    <div className="flex gap-2">
                      <Input
                        id="fire-delivery-key"
                        value={deliveryKey}
                        onChange={(e) => setDeliveryKey(e.target.value)}
                      />
                      <Button
                        type="button"
                        variant="outline"
                        onClick={() => setDeliveryKey(generateDeliveryKey())}
                      >
                        Tạo mã mới
                      </Button>
                    </div>
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="fire-mode">Chế độ</Label>
                    <select
                      id="fire-mode"
                      className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                      value={fireMode}
                      onChange={(e) => setFireMode(e.target.value as 'live' | 'test')}
                    >
                      <option value="live">live (thực thi thật)</option>
                      <option value="test">test (chạy thử)</option>
                    </select>
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="fire-resume-stage">Resume from stage (tùy chọn)</Label>
                    <Input
                      id="fire-resume-stage"
                      placeholder="implement"
                      value={resumeFromStage}
                      onChange={(e) => setResumeFromStage(e.target.value)}
                    />
                  </div>
                  <div className="flex items-center gap-4 pt-6 sm:col-span-2">
                    <label className="inline-flex items-center gap-2 text-xs">
                      <input
                        type="checkbox"
                        checked={useLastDelivery}
                        onChange={(e) => setUseLastDelivery(e.target.checked)}
                      />
                      <span>Dùng delivery gần nhất (use_last_delivery)</span>
                    </label>
                    <label className="inline-flex items-center gap-2 text-xs">
                      <input
                        type="checkbox"
                        checked={skipWaits}
                        onChange={(e) => setSkipWaits(e.target.checked)}
                      />
                      <span>Bỏ qua bước chờ (skip_waits)</span>
                    </label>
                  </div>
                </div>

                {!useLastDelivery && (
                  <div className="space-y-1">
                    <Label htmlFor="fire-sample-payload">Sample Payload (JSON)</Label>
                    <textarea
                      id="fire-sample-payload"
                      rows={4}
                      className="w-full rounded-md border border-border bg-background p-2 text-xs font-mono"
                      value={samplePayloadText}
                      onChange={(e) => setSamplePayloadText(e.target.value)}
                    />
                  </div>
                )}

                {fireError && (
                  <p role="alert" className="text-xs text-destructive">
                    {fireError}
                  </p>
                )}

                <div className="flex items-center gap-2">
                  <Button type="submit" disabled={fireMut.isPending}>
                    {fireMut.isPending ? 'Đang kích hoạt…' : 'Thực thi Fire'}
                  </Button>
                </div>
              </form>

              {fireResult && (
                <div className="rounded border border-border bg-background p-3 text-xs space-y-1">
                  <div>
                    Kết quả: <strong>{fireResult.fired}</strong> work item · Chế độ:{' '}
                    <Badge variant="outline">{fireResult.mode}</Badge>
                    {fireResult.is_test ? ' (Test)' : ''}
                  </div>
                  <div>
                    Work Items: {fireResult.work_item_ids.join(', ') || '—'}
                  </div>
                  {fireResult.delivery_id && (
                    <div className="font-mono">Delivery ID: {fireResult.delivery_id}</div>
                  )}
                  {fireResult.skip_reason && (
                    <div className="text-destructive">Lý do bỏ qua: {fireResult.skip_reason}</div>
                  )}
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 1b: Cron Calendar Preview (F19 / F17-Δ9 #70) */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Xem trước lịch Cron (Calendar Preview)</CardTitle>
          <CardDescription>
            Kiểm tra các mốc chạy kế tiếp có spread xác định (/api/v1/automations/calendar-preview).
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-end gap-2">
            <div className="space-y-1">
              <Label htmlFor="cal-expr" className="text-xs">Cron expression</Label>
              <Input
                id="cal-expr"
                value={cronExpr}
                onChange={(e) => setCronExpr(e.target.value)}
                placeholder="0 9 * * 1-5"
                className="h-8 w-44 text-xs font-mono"
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="cal-count" className="text-xs">Số lần</Label>
              <Input
                id="cal-count"
                type="number"
                min="1"
                max="50"
                value={cronCount}
                onChange={(e) => setCronCount(e.target.value)}
                className="h-8 w-20 text-xs"
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="cal-spread" className="text-xs">Spread (giây)</Label>
              <Input
                id="cal-spread"
                type="number"
                min="0"
                value={cronSpread}
                onChange={(e) => setCronSpread(e.target.value)}
                className="h-8 w-24 text-xs"
              />
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={calendarMut.isPending || !cronExpr.trim()}
              onClick={() => calendarMut.mutate()}
            >
              {calendarMut.isPending ? 'Đang tính…' : 'Xem trước lịch'}
            </Button>
          </div>
          {calendarError ? (
            <p role="alert" className="text-xs text-destructive">{calendarError}</p>
          ) : null}
          {calendarRuns ? (
            <ul className="rounded-md border border-border bg-muted/20 p-2 text-xs font-mono space-y-1">
              {calendarRuns.map((ts, idx) => (
                <li key={`${ts}-${idx}`}>{new Date(ts).toLocaleString()} ({ts})</li>
              ))}
            </ul>
          ) : null}
        </CardContent>
      </Card>

      {/* Section 2: Integrations */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Tích hợp (Integrations)</CardTitle>
          <CardDescription>
            Trạng thái kết nối GitHub, Linear, Slack, các kênh dự kiến và custom webhooks.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {integrations.length === 0 && !integrationsQuery.isLoading ? (
            <EmptyState message="Không có thông tin tích hợp." />
          ) : (
            <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-3">
              {integrations.map((item) => (
                <div key={item.provider} className="rounded-md border border-border p-3 space-y-2 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-sm">{item.provider}</span>
                    <div className="flex gap-1">
                      <Badge variant={statusBadgeVariant(item.status)}>{item.status}</Badge>
                      <Badge variant={item.configured ? 'default' : 'secondary'}>
                        {item.configured ? 'Đã khai báo' : 'Chưa khai báo'}
                      </Badge>
                    </div>
                  </div>
                  <div className="text-muted-foreground">
                    Secret: {item.secret_configured ? 'Đã cấu hình' : 'Chưa có'} · Automations bật:{' '}
                    {item.enabled_automations}
                  </div>
                  <div className="font-mono break-all text-muted-foreground">
                    {item.webhook_url || item.webhook_path}
                  </div>
                  {item.events.length > 0 && (
                    <div className="flex flex-wrap gap-1">
                      {item.events.map((ev) => (
                        <Badge key={ev} variant="outline">
                          {ev}
                        </Badge>
                      ))}
                    </div>
                  )}
                  {item.last_delivery && (
                    <div className="rounded bg-muted/50 p-2">
                      Delivery cuối: {item.last_delivery.event_kind} ({item.last_delivery.process_status})
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

          {customWebhooks.length > 0 && (
            <div className="space-y-1.5">
              <h3 className="text-sm font-semibold">Custom Webhooks</h3>
              <div className="rounded-md border border-border overflow-x-auto">
                <table className="w-full text-xs">
                  <thead className="bg-muted/50">
                    <tr>
                      <th className="text-left p-2">Tên</th>
                      <th className="text-left p-2">Auth / Signature</th>
                      <th className="text-left p-2">Trạng thái</th>
                      <th className="text-left p-2">Đường dẫn</th>
                    </tr>
                  </thead>
                  <tbody>
                    {customWebhooks.map((cw) => (
                      <tr key={cw.name} className="border-t border-border">
                        <td className="p-2 font-medium">{cw.name}</td>
                        <td className="p-2 font-mono">
                          {cw.auth_mode} / {cw.signature_scheme}
                        </td>
                        <td className="p-2">
                          <Badge variant={cw.enabled ? 'success' : 'secondary'}>
                            {cw.enabled ? 'Bật' : 'Tắt'}
                          </Badge>{' '}
                          <Badge variant="outline">
                            {cw.secret_configured ? 'Có secret' : 'Thiếu secret'}
                          </Badge>
                        </td>
                        <td className="p-2 font-mono">{cw.webhook_path}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 3: Delivery Logs */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Nhật ký Webhook Deliveries</CardTitle>
          <CardDescription>
            Lọc theo nguồn (source), trạng thái xử lý và bật chế độ xem payload đã ẩn bí mật.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-end gap-3">
            <div className="space-y-1 min-w-[160px]">
              <Label htmlFor="del-source">Nguồn (source)</Label>
              <Input
                id="del-source"
                placeholder="github, slack, manual..."
                value={sourceFilter}
                onChange={(e) => setSourceFilter(e.target.value)}
              />
            </div>
            <div className="space-y-1 min-w-[160px]">
              <Label htmlFor="del-status">Trạng thái</Label>
              <Input
                id="del-status"
                placeholder="accepted, matched, dispatched, done, ignored, failed..."
                value={statusFilter}
                onChange={(e) => setStatusFilter(e.target.value)}
              />
            </div>
            <label className="inline-flex items-center gap-2 text-xs pb-2">
              <input
                type="checkbox"
                checked={includePayload}
                onChange={(e) => setIncludePayload(e.target.checked)}
              />
              <span>Hiển thị payload (đã ẩn bí mật)</span>
            </label>
          </div>

          <div className="rounded-md border border-border overflow-x-auto">
            <table className="w-full text-xs">
              <thead className="bg-muted/50">
                <tr>
                  <th className="text-left p-2">Nguồn / Delivery ID</th>
                  <th className="text-left p-2">Sự kiện</th>
                  <th className="text-left p-2">Chữ ký &amp; Trạng thái</th>
                  <th className="text-left p-2">Work Items</th>
                  <th className="text-left p-2">Thời điểm</th>
                </tr>
              </thead>
              <tbody>
                {deliveries.map((d) => (
                  <tr key={d.id} className="border-t border-border align-top">
                    <td className="p-2">
                      <div className="font-medium">{d.source}</div>
                      <div className="font-mono text-muted-foreground">{d.delivery_id}</div>
                    </td>
                    <td className="p-2 font-mono">{d.event_kind}</td>
                    <td className="p-2 space-y-1">
                      <div className="flex gap-1 flex-wrap">
                        <Badge variant={d.signature_ok ? 'success' : 'destructive'}>
                          {d.signature_ok ? 'Chữ ký OK' : 'Sai chữ ký'}
                        </Badge>
                        <Badge variant={statusBadgeVariant(d.process_status)}>
                          {d.process_status}
                        </Badge>
                        {d.is_test && <Badge variant="outline">test</Badge>}
                      </div>
                      {d.skip_reason && (
                        <div className="text-muted-foreground">Bỏ qua: {d.skip_reason}</div>
                      )}
                      {d.error && <div className="text-destructive">Lỗi: {d.error}</div>}
                      {includePayload && d.payload !== undefined && (
                        <pre className="mt-1 max-w-md whitespace-pre-wrap rounded bg-muted/50 p-2 font-mono text-[11px] overflow-x-auto">
                          {JSON.stringify(d.payload, null, 2)}
                        </pre>
                      )}
                    </td>
                    <td className="p-2 font-mono">
                      {d.work_item_ids?.length
                        ? d.work_item_ids.join(', ')
                        : d.work_item_id || '—'}
                    </td>
                    <td className="p-2">{d.received_at}</td>
                  </tr>
                ))}
                {deliveries.length === 0 && (
                  <tr>
                    <td colSpan={5} className="p-4 text-center text-muted-foreground">
                      Chưa có bản ghi delivery nào khớp bộ lọc.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
