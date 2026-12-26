import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  type DefinitionSnapshot,
  type Diagnostic,
  type DryRunResponse,
  type FactoryDetail,
  type FactoryFileInput,
  type SyncFactoryDefinitionResponse,
  type ValidationReport,
  applyFactoryDefinition,
  dryRunFactory,
  getActiveDefinitionId,
  listFactoryDefinitions,
  syncFactoryDefinition,
  validateFactoryDefinition,
} from '~/api/factories';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { buildStarterFiles } from '~/lib/factoryTemplates';

function formatDateTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString('vi-VN');
}

function diagnosticBadgeVariant(
  severity: string,
): 'destructive' | 'warning' | 'secondary' {
  if (severity === 'error') return 'destructive';
  if (severity === 'warning') return 'warning';
  return 'secondary';
}

function pickInitialPath(files: FactoryFileInput[]): string {
  if (files.some((f) => f.path === 'factory.yaml')) return 'factory.yaml';
  return files[0]?.path ?? '';
}

export function DefinitionTab({
  factory,
  onDefinitionChanged,
}: {
  factory: FactoryDetail;
  onDefinitionChanged?: () => void;
}) {
  const queryClient = useQueryClient();
  const activeDefId = getActiveDefinitionId(factory);

  const [files, setFiles] = useState<FactoryFileInput[]>(() =>
    buildStarterFiles('standard', factory.name),
  );
  const [selectedPath, setSelectedPath] = useState<string>('factory.yaml');
  const [initializedFromSnapshot, setInitializedFromSnapshot] = useState(false);

  const [newFilePath, setNewFilePath] = useState('');
  const [fileError, setFileError] = useState<string | null>(null);
  const [applyMessage, setApplyMessage] = useState('');
  const [syncRef, setSyncRef] = useState(factory.git?.ref ?? 'main');

  const [validationReport, setValidationReport] = useState<ValidationReport | null>(null);
  const [dryRunResult, setDryRunResult] = useState<DryRunResponse | null>(null);
  const [syncResult, setSyncResult] = useState<SyncFactoryDefinitionResponse | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const dryRunMutation = useMutation({
    mutationFn: () => dryRunFactory(factory.id),
    onSuccess: (res) => {
      setActionError(null);
      setDryRunResult(res);
      emitToast(`Dry run hoàn tất (${res.plan.stages.length} stage).`, 'success');
    },
    onError: (err) => {
      setDryRunResult(null);
      setActionError(err instanceof Error ? err.message : String(err));
    },
  });

  const [rollbackTarget, setRollbackTarget] = useState<DefinitionSnapshot | null>(null);

  const definitionsQuery = useQuery({
    queryKey: ['factory-definitions', factory.id],
    queryFn: () => listFactoryDefinitions(factory.id, { include: 'files' }),
  });

  useEffect(() => {
    if (initializedFromSnapshot) return;
    const snapshots = definitionsQuery.data?.items;
    if (!snapshots || snapshots.length === 0) return;
    const preferred =
      snapshots.find((s) => s.id === activeDefId && s.files && s.files.length > 0) ??
      snapshots.find((s) => s.files && s.files.length > 0);
    if (preferred?.files && preferred.files.length > 0) {
      const loaded = preferred.files.map((f) => ({ path: f.path, content: f.content }));
      setFiles(loaded);
      setSelectedPath(pickInitialPath(loaded));
    }
    setInitializedFromSnapshot(true);
  }, [activeDefId, definitionsQuery.data, initializedFromSnapshot]);

  const invalidateAfterChange = () => {
    void queryClient.invalidateQueries({ queryKey: ['factory', factory.id] });
    void queryClient.invalidateQueries({ queryKey: ['factory-definitions', factory.id] });
    void queryClient.invalidateQueries({ queryKey: ['factories'] });
    onDefinitionChanged?.();
  };

  const validateMutation = useMutation({
    mutationFn: () =>
      validateFactoryDefinition(factory.id, {
        source: 'files',
        files,
        options: { MaxErrors: 100 },
      }),
    onSuccess: (report) => {
      setActionError(null);
      setValidationReport(report);
      if (report.ok) {
        emitToast('Định nghĩa hợp lệ.', 'success');
      } else {
        emitToast(
          `Phát hiện ${report.diagnostics.length} chẩn đoán khi kiểm tra định nghĩa.`,
          'error',
        );
      }
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setActionError(msg);
      emitToast(`Kiểm tra thất bại: ${msg}`, 'error');
    },
  });

  const applyMutation = useMutation({
    mutationFn: () =>
      applyFactoryDefinition(factory.id, {
        source: 'managed',
        files,
        message: applyMessage.trim() || undefined,
        expected_active_id: activeDefId ?? undefined,
      }),
    onSuccess: (res) => {
      setActionError(null);
      if (res.applied) {
        emitToast(`Đã áp dụng snapshot mới (${res.definition_id}).`, 'success');
      } else {
        emitToast('Định nghĩa không thay đổi so với snapshot hiện tại.', 'default');
      }
      if (res.warnings && res.warnings.length > 0) {
        setValidationReport({
          ok: true,
          sha256: res.sha256,
          diagnostics: res.warnings,
          truncated: false,
        });
      }
      invalidateAfterChange();
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setActionError(msg);
      emitToast(`Áp dụng định nghĩa thất bại: ${msg}`, 'error');
    },
  });

  const rollbackMutation = useMutation({
    mutationFn: (snap: DefinitionSnapshot) =>
      applyFactoryDefinition(factory.id, {
        source: 'rollback',
        rollback_to: snap.id,
        message: `Khôi phục về snapshot #${snap.seq} (${snap.id})`,
      }),
    onSuccess: (res) => {
      setRollbackTarget(null);
      setActionError(null);
      emitToast(`Đã khôi phục định nghĩa (${res.definition_id}).`, 'success');
      invalidateAfterChange();
    },
    onError: (err) => {
      setRollbackTarget(null);
      const msg = err instanceof Error ? err.message : String(err);
      setActionError(msg);
      emitToast(`Khôi phục thất bại: ${msg}`, 'error');
    },
  });

  const syncMutation = useMutation({
    mutationFn: () =>
      syncFactoryDefinition(factory.id, {
        ref: syncRef.trim() || undefined,
        expected_active_id: activeDefId ?? undefined,
      }),
    onSuccess: (res) => {
      setActionError(null);
      setSyncResult(res);
      if (res.validation) {
        setValidationReport(res.validation);
      }
      if (!res.changed) {
        emitToast(`Git đã đồng bộ mới nhất (${res.commit}).`, 'default');
      } else if (res.applied) {
        emitToast(`Đã đồng bộ và áp dụng commit ${res.commit}.`, 'success');
        invalidateAfterChange();
      } else {
        emitToast('Commit mới từ Git không hợp lệ, chưa thể áp dụng.', 'error');
      }
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setActionError(msg);
      emitToast(`Đồng bộ Git thất bại: ${msg}`, 'error');
    },
  });

  const loadSnapshotIntoEditor = (snap: DefinitionSnapshot) => {
    const snapFiles = (snap.files ?? []).map((f) => ({ path: f.path, content: f.content }));
    if (snapFiles.length === 0) {
      emitToast('Snapshot này không chứa nội dung file để nạp.', 'error');
      return;
    }
    setInitializedFromSnapshot(true);
    setFiles(snapFiles);
    setSelectedPath(pickInitialPath(snapFiles));
    setValidationReport(null);
    setActionError(null);
    emitToast(`Đã nạp snapshot #${snap.seq} vào trình soạn.`, 'success');
  };

  const loadTemplate = (preset: 'standard' | 'minimal') => {
    const templateFiles = buildStarterFiles(preset, factory.name);
    setInitializedFromSnapshot(true);
    setFiles(templateFiles);
    setSelectedPath(pickInitialPath(templateFiles));
    setValidationReport(null);
    setActionError(null);
    emitToast(
      preset === 'standard' ? 'Đã nạp Template Chuẩn.' : 'Đã nạp Template Tối giản.',
      'default',
    );
  };

  const handleAddFile = () => {
    const cleanPath = newFilePath.trim().replace(/^\/+/, '');
    if (!cleanPath) {
      setFileError('Vui lòng nhập đường dẫn file.');
      return;
    }
    if (files.some((f) => f.path === cleanPath)) {
      setFileError(`File "${cleanPath}" đã tồn tại.`);
      return;
    }
    setFileError(null);
    const updated = [...files, { path: cleanPath, content: '' }];
    setFiles(updated);
    setSelectedPath(cleanPath);
    setNewFilePath('');
  };

  const handleDeleteFile = (pathToDelete: string) => {
    if (files.length <= 1) {
      setFileError('Cần giữ lại ít nhất 1 file trong cây định nghĩa.');
      return;
    }
    setFileError(null);
    const next = files.filter((f) => f.path !== pathToDelete);
    setFiles(next);
    if (selectedPath === pathToDelete) {
      setSelectedPath(pickInitialPath(next));
    }
  };

  const handleUpdateActiveContent = (content: string) => {
    setFiles((prev) =>
      prev.map((f) => (f.path === selectedPath ? { ...f, content } : f)),
    );
  };

  const activeFile = files.find((f) => f.path === selectedPath) ?? files[0];
  const snapshots = definitionsQuery.data?.items ?? [];
  const isGitBacked = factory.source === 'git';

  return (
    <div className="space-y-6">
      {/* Snapshots Card */}
      <Card>
        <CardHeader className="pb-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div>
              <CardTitle className="text-lg">Lịch sử Snapshot Định nghĩa</CardTitle>
              <CardDescription>
                Các bản chụp bất biến của Open Factory Spec v0.2.0 đã được áp dụng cho nhà máy.
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <DelayedLoadingStatus loading={definitionsQuery.isFetching} label="Đang tải…" />
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void definitionsQuery.refetch()}
              >
                Làm mới
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent>
          {definitionsQuery.error ? (
            <QueryErrorBanner resource="danh sách snapshot" error={definitionsQuery.error} />
          ) : snapshots.length === 0 && !definitionsQuery.isLoading ? (
            <EmptyState
              message="Chưa có snapshot định nghĩa nào được áp dụng."
              hint="Hãy sử dụng trình soạn bên dưới để kiểm tra và áp dụng định nghĩa đầu tiên."
            />
          ) : (
            <div className="rounded-md border border-border overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="bg-muted/50 text-left">
                  <tr>
                    <th className="px-3 py-2">Seq</th>
                    <th className="px-3 py-2">ID</th>
                    <th className="px-3 py-2">Nguồn</th>
                    <th className="px-3 py-2">SHA256</th>
                    <th className="px-3 py-2">Người áp dụng</th>
                    <th className="px-3 py-2">Thời gian</th>
                    <th className="px-3 py-2 text-right">Thao tác</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {snapshots.map((snap) => {
                    const isActive = snap.id === activeDefId;
                    return (
                      <tr key={snap.id}>
                        <td className="px-3 py-2 font-mono">#{snap.seq}</td>
                        <td className="px-3 py-2">
                          <div className="flex items-center gap-2 flex-wrap">
                            <code className="text-xs">{snap.id}</code>
                            {isActive ? <Badge variant="success">Đang hoạt động</Badge> : null}
                          </div>
                        </td>
                        <td className="px-3 py-2">{snap.origin}</td>
                        <td className="px-3 py-2 font-mono text-xs" title={snap.sha256}>
                          {snap.sha256.slice(0, 12)}
                        </td>
                        <td className="px-3 py-2">{snap.applied_by}</td>
                        <td className="px-3 py-2 text-xs text-muted-foreground">
                          {formatDateTime(snap.applied_at)}
                        </td>
                        <td className="px-3 py-2 text-right space-x-2 whitespace-nowrap">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            onClick={() => loadSnapshotIntoEditor(snap)}
                          >
                            Nạp vào trình soạn
                          </Button>
                          <Button
                            type="button"
                            variant="secondary"
                            size="sm"
                            disabled={isActive || rollbackMutation.isPending}
                            onClick={() => setRollbackTarget(snap)}
                          >
                            Khôi phục
                          </Button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>

      {/* File Tree Editor */}
      <Card>
        <CardHeader className="pb-3">
          <div className="flex items-start justify-between gap-3 flex-wrap">
            <div>
              <CardTitle className="text-lg">Trình soạn Định nghĩa Nhà máy</CardTitle>
              <CardDescription>
                Chỉnh sửa cây tệp định nghĩa, kiểm tra hợp lệ và áp dụng hoặc đồng bộ từ Git.
              </CardDescription>
            </div>
            <div className="flex items-center gap-2 flex-wrap">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => loadTemplate('standard')}
              >
                Nạp Template Chuẩn
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => loadTemplate('minimal')}
              >
                Nạp Template Tối giản
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
            {/* Sidebar file tree */}
            <div className="lg:col-span-4 space-y-3 rounded-md border border-border p-3">
              <div className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                Cây tệp ({files.length})
              </div>
              <div className="space-y-1 max-h-80 overflow-y-auto">
                {files.map((f) => {
                  const isCurrent = f.path === activeFile?.path;
                  return (
                    <div
                      key={f.path}
                      className={`flex items-center justify-between gap-2 rounded px-2 py-1.5 text-xs ${
                        isCurrent ? 'bg-muted font-semibold text-foreground' : 'hover:bg-muted/50'
                      }`}
                    >
                      <button
                        type="button"
                        className="flex-1 text-left font-mono truncate"
                        onClick={() => setSelectedPath(f.path)}
                      >
                        {f.path}
                      </button>
                      <button
                        type="button"
                        aria-label={`Xóa file ${f.path}`}
                        className="text-muted-foreground hover:text-destructive px-1"
                        onClick={() => handleDeleteFile(f.path)}
                      >
                        ×
                      </button>
                    </div>
                  );
                })}
              </div>

              <div className="pt-2 border-t border-border space-y-2">
                <Label htmlFor="def-new-file-path" className="text-xs">
                  + Thêm file mới
                </Label>
                <div className="flex gap-2">
                  <Input
                    id="def-new-file-path"
                    className="h-8 text-xs font-mono"
                    placeholder="VD: stages/qa.md"
                    value={newFilePath}
                    onChange={(e) => setNewFilePath(e.target.value)}
                  />
                  <Button type="button" size="sm" variant="outline" onClick={handleAddFile}>
                    Thêm file
                  </Button>
                </div>
                {fileError ? (
                  <p role="alert" className="text-xs text-destructive">
                    {fileError}
                  </p>
                ) : null}
              </div>
            </div>

            {/* Active file content */}
            <div className="lg:col-span-8 space-y-2">
              <div className="flex items-center justify-between">
                <Label htmlFor="def-file-content" className="font-mono text-xs">
                  {activeFile?.path ?? 'Chưa chọn tệp'}
                </Label>
                <span className="text-xs text-muted-foreground">
                  {activeFile ? `${activeFile.content.length} ký tự` : ''}
                </span>
              </div>
              <textarea
                id="def-file-content"
                rows={16}
                className="flex w-full rounded-md border border-border bg-background px-3 py-2 font-mono text-xs leading-relaxed focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                value={activeFile?.content ?? ''}
                onChange={(e) => handleUpdateActiveContent(e.target.value)}
              />
            </div>
          </div>

          {/* Actions bar */}
          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-end pt-2 border-t border-border">
            <div className="lg:col-span-5 space-y-1">
              <Label htmlFor="def-apply-message" className="text-xs">
                Ghi chú phiên bản áp dụng (tùy chọn)
              </Label>
              <Input
                id="def-apply-message"
                placeholder="VD: Cập nhật quy trình review"
                value={applyMessage}
                onChange={(e) => setApplyMessage(e.target.value)}
              />
            </div>

            <div className="lg:col-span-3 space-y-1">
              <Label htmlFor="def-sync-ref" className="text-xs">
                Git ref đồng bộ {isGitBacked ? '' : '(chỉ nguồn Git)'}
              </Label>
              <Input
                id="def-sync-ref"
                disabled={!isGitBacked}
                placeholder="main"
                value={syncRef}
                onChange={(e) => setSyncRef(e.target.value)}
              />
            </div>

            <div className="lg:col-span-4 flex flex-wrap gap-2 justify-end">
              <Button
                type="button"
                variant="outline"
                disabled={validateMutation.isPending}
                onClick={() => validateMutation.mutate()}
              >
                {validateMutation.isPending ? 'Đang kiểm tra…' : 'Kiểm tra'}
              </Button>
              <Button
                type="button"
                variant="outline"
                disabled={!activeDefId || dryRunMutation.isPending}
                title={activeDefId ? 'Chạy thử kế hoạch từ snapshot active (không gửi run)' : 'Cần áp dụng snapshot trước khi dry run'}
                onClick={() => dryRunMutation.mutate()}
              >
                {dryRunMutation.isPending ? 'Đang chạy thử…' : 'Chạy thử (Dry run)'}
              </Button>
              <Button
                type="button"
                disabled={applyMutation.isPending}
                onClick={() => applyMutation.mutate()}
              >
                {applyMutation.isPending ? 'Đang áp dụng…' : 'Áp dụng'}
              </Button>
              <Button
                type="button"
                variant="secondary"
                disabled={!isGitBacked || syncMutation.isPending}
                title={
                  isGitBacked
                    ? 'Đồng bộ định nghĩa từ kho Git'
                    : 'Chỉ khả dụng cho nhà máy dùng nguồn Git'
                }
                onClick={() => syncMutation.mutate()}
              >
                {syncMutation.isPending ? 'Đang đồng bộ…' : 'Đồng bộ Git'}
              </Button>
            </div>
          </div>

          {actionError ? (
            <div
              role="alert"
              className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive"
            >
              {actionError}
            </div>
          ) : null}

          {dryRunResult ? (
            <div
              role="region"
              aria-label="Kết quả Dry run"
              className="rounded-md border border-border bg-muted/30 p-3 text-xs space-y-2"
            >
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="font-semibold">
                  Kế hoạch Dry run (F16-Δ9) · snapshot <code>{dryRunResult.definition_id}</code>
                </div>
                <Badge variant="outline">
                  {dryRunResult.plan.stages.length} stage · {dryRunResult.plan.warnings.length} cảnh báo
                </Badge>
              </div>
              {dryRunResult.plan.warnings.length > 0 ? (
                <ul className="list-disc pl-5 text-amber-700 dark:text-amber-300 space-y-0.5">
                  {dryRunResult.plan.warnings.map((w, idx) => (
                    <li key={idx}>{w}</li>
                  ))}
                </ul>
              ) : null}
              {dryRunResult.plan.foreman ? (
                <div>
                  Foreman: <code>{dryRunResult.plan.foreman.worker}</code>
                  {dryRunResult.plan.foreman.engine ? ` (${dryRunResult.plan.foreman.engine})` : ''}
                </div>
              ) : null}
              <div className="space-y-1">
                {dryRunResult.plan.stages.map((st) => (
                  <div key={st.path} className="rounded border border-border bg-background px-2 py-1.5 flex flex-wrap items-center justify-between gap-2">
                    <span className="font-mono font-medium">{st.path}</span>
                    <div className="flex flex-wrap items-center gap-1">
                      {st.agent ? (
                        <Badge variant="secondary">
                          {st.agent.worker}
                          {st.agent.engine ? ` · ${st.agent.engine}` : ''}
                          {st.agent.model ? ` · ${st.agent.model}` : ''}
                        </Badge>
                      ) : null}
                      {(st.gates ?? []).map((g) => (
                        <Badge key={g} variant="warning">gate:{g}</Badge>
                      ))}
                      {(st.next ?? []).map((e, i) => (
                        <Badge key={`${e.to}-${i}`} variant="outline">→ {e.to}</Badge>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          ) : null}

          {syncResult ? (
            <div className="rounded-md border border-border bg-muted/30 p-3 text-xs space-y-1">
              <div className="font-semibold">Kết quả Đồng bộ Git</div>
              <div>
                Commit: <code>{syncResult.commit}</code> • Thay đổi:{' '}
                <strong>{syncResult.changed ? 'Có' : 'Không'}</strong>
                {syncResult.changed ? (
                  <>
                    {' '}
                    • Áp dụng: <strong>{syncResult.applied ? 'Thành công' : 'Không'}</strong>
                  </>
                ) : null}
              </div>
            </div>
          ) : null}

          {validationReport ? (
            <div className="rounded-md border border-border p-4 space-y-3">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="flex items-center gap-2">
                  <span className="text-sm font-semibold">Báo cáo kiểm tra</span>
                  <Badge variant={validationReport.ok ? 'success' : 'destructive'}>
                    {validationReport.ok ? 'Hợp lệ' : 'Không hợp lệ'}
                  </Badge>
                  {validationReport.truncated ? (
                    <Badge variant="warning">Danh sách lỗi đã bị cắt gọn</Badge>
                  ) : null}
                </div>
                <div className="text-xs text-muted-foreground font-mono">
                  {validationReport.sha256 ? `sha256: ${validationReport.sha256.slice(0, 12)}` : ''}
                </div>
              </div>

              {validationReport.diagnostics.length === 0 ? (
                <p className="text-xs text-muted-foreground">Không có lỗi hoặc cảnh báo nào.</p>
              ) : (
                <div className="space-y-2">
                  {validationReport.diagnostics.map((d: Diagnostic, idx: number) => (
                    <div
                      key={`${d.code}-${d.path}-${d.line}-${idx}`}
                      className="rounded border border-border p-2.5 text-xs space-y-1"
                    >
                      <div className="flex items-center gap-2 flex-wrap">
                        <Badge variant={diagnosticBadgeVariant(d.severity)}>{d.severity}</Badge>
                        <code className="font-semibold">{d.code}</code>
                        <span className="font-mono text-muted-foreground">
                          {d.path}:{d.line}:{d.column ?? d.col ?? 0}
                        </span>
                      </div>
                      <p>{d.message}</p>
                    </div>
                  ))}
                </div>
              )}
            </div>
          ) : null}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={Boolean(rollbackTarget)}
        title="Khôi phục định nghĩa nhà máy"
        description={
          rollbackTarget
            ? `Bạn có chắc chắn muốn khôi phục về snapshot #${rollbackTarget.seq} (${rollbackTarget.id})? Hành động này sẽ tạo một snapshot mới trỏ về nội dung cũ.`
            : ''
        }
        confirmLabel="Xác nhận khôi phục"
        cancelLabel="Hủy"
        onConfirm={() => {
          if (rollbackTarget) rollbackMutation.mutate(rollbackTarget);
        }}
        onCancel={() => setRollbackTarget(null)}
      />
    </div>
  );
}
