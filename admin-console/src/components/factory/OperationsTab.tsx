import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import {
  fetchArtifactContent,
  getWorkspaceSpendLimits,
  listFactoryArtifacts,
  listWorkItems,
  purgeArtifact,
  revokeArtifact,
  updateWorkspaceSpendLimits,
  uploadArtifactJson,
  uploadArtifactMultipart,
  type Artifact,
  type ArtifactKind,
  type FactoryDetail,
  type SpendLimitOverride,
  type SpendLimitPeriod,
  type SpendOverrideMode,
} from '~/api/factories';
import { ArtifactPreviewModal } from '~/components/ArtifactPreviewModal';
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
import FactoryImprovements from '~/screens/FactoryImprovements';
import FactoryMetrics from '~/screens/FactoryMetrics';

export interface OperationsTabProps {
  factory: FactoryDetail;
}

const ARTIFACT_KINDS: Array<{ value: ArtifactKind; label: string }> = [
  { value: 'plan', label: 'plan (Kế hoạch)' },
  { value: 'report', label: 'report (Báo cáo)' },
  { value: 'screenshot', label: 'screenshot (Ảnh chụp)' },
  { value: 'recording', label: 'recording (Bản ghi)' },
  { value: 'pr_link', label: 'pr_link (Pull Request)' },
  { value: 'preview_url', label: 'preview_url (Link xem trước)' },
];

type UploadMode = 'text' | 'link' | 'file';

interface OverrideRow {
  principal_id: string;
  mode: SpendOverrideMode;
  limit_usd: string;
}

interface PreviewState {
  artifact: Artifact;
  contentType: string;
  filename: string | null;
  text?: string;
  objectUrl: string | null;
}

function defaultUploadModeForKind(kind: ArtifactKind): UploadMode {
  if (kind === 'pr_link' || kind === 'preview_url') return 'link';
  if (kind === 'screenshot' || kind === 'recording') return 'file';
  return 'text';
}

function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes)) return '—';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function OperationsTab({ factory }: OperationsTabProps) {
  const qc = useQueryClient();

  // --- Artifacts queries ---
  const [filterKind, setFilterKind] = useState('');
  const [filterWorkItemId, setFilterWorkItemId] = useState('');

  const workItemsQuery = useQuery({
    queryKey: ['factory-work-items-for-artifacts', factory.id],
    queryFn: () => listWorkItems(factory.id, { limit: 100 }),
    enabled: factory.id !== '',
  });

  const artifactsQuery = useQuery({
    queryKey: ['factory-artifacts', factory.id, filterKind, filterWorkItemId],
    queryFn: () =>
      listFactoryArtifacts(factory.id, {
        kind: filterKind || undefined,
        work_item_id: filterWorkItemId.trim() || undefined,
      }),
    enabled: factory.id !== '',
  });

  const workItems = workItemsQuery.data?.items ?? [];
  const artifacts = artifactsQuery.data?.items ?? [];

  // --- Upload Artifact Form ---
  const [kind, setKind] = useState<ArtifactKind>('plan');
  const [uploadMode, setUploadMode] = useState<UploadMode>('text');
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [workItemId, setWorkItemId] = useState('');
  const [improvementId, setImprovementId] = useState('');
  const [textContent, setTextContent] = useState('');
  const [externalUrl, setExternalUrl] = useState('');
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [uploadError, setUploadError] = useState<string | null>(null);

  const handleKindChange = (nextKind: ArtifactKind) => {
    setKind(nextKind);
    setUploadMode(defaultUploadModeForKind(nextKind));
  };

  const uploadMut = useMutation({
    mutationFn: async () => {
      const trimmedTitle = title.trim();
      const trimmedWorkItem = workItemId.trim();
      const trimmedImprovement = improvementId.trim();

      if (!trimmedTitle) {
        throw new Error('Vui lòng nhập tiêu đề artifact.');
      }
      if (kind !== 'pr_link' && !trimmedWorkItem) {
        throw new Error(`Loại "${kind}" bắt buộc phải chọn hoặc nhập Work Item ID.`);
      }
      if (kind === 'pr_link' && !trimmedWorkItem && !trimmedImprovement) {
        throw new Error('Loại "pr_link" yêu cầu Work Item ID hoặc Improvement ID.');
      }

      if (uploadMode === 'file') {
        if (!selectedFile) {
          throw new Error('Vui lòng chọn tệp để tải lên.');
        }
        const fd = new FormData();
        fd.append('kind', kind);
        fd.append('title', trimmedTitle);
        if (trimmedWorkItem) fd.append('work_item_id', trimmedWorkItem);
        if (description.trim()) fd.append('description', description.trim());
        fd.append('file', selectedFile);
        return uploadArtifactMultipart(factory.id, fd);
      }

      if (uploadMode === 'link') {
        const trimmedUrl = externalUrl.trim();
        if (!trimmedUrl) {
          throw new Error('Vui lòng nhập URL hợp lệ.');
        }
        return uploadArtifactJson(factory.id, {
          kind,
          title: trimmedTitle,
          description: description.trim() || undefined,
          work_item_id: trimmedWorkItem || undefined,
          improvement_id: trimmedImprovement || undefined,
          url: trimmedUrl,
        });
      }

      if (!textContent.trim()) {
        throw new Error('Vui lòng nhập nội dung text/JSON.');
      }
      return uploadArtifactJson(factory.id, {
        kind,
        title: trimmedTitle,
        description: description.trim() || undefined,
        work_item_id: trimmedWorkItem || undefined,
        improvement_id: trimmedImprovement || undefined,
        content: textContent,
      });
    },
    onSuccess: (res) => {
      setUploadError(null);
      setTitle('');
      setDescription('');
      setTextContent('');
      setExternalUrl('');
      setSelectedFile(null);
      emitToast(`Đã tải lên artifact ${res.artifact.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['factory-artifacts', factory.id] });
    },
    onError: (err) => {
      setUploadError(err instanceof Error ? err.message : String(err));
    },
  });

  // --- Preview / Download / Revoke / Purge ---
  const [preview, setPreview] = useState<PreviewState | null>(null);
  const [sandboxArtifact, setSandboxArtifact] = useState<Artifact | null>(null);
  const [purgeTarget, setPurgeTarget] = useState<Artifact | null>(null);

  useEffect(() => {
    return () => {
      if (preview?.objectUrl && typeof URL.revokeObjectURL === 'function') {
        URL.revokeObjectURL(preview.objectUrl);
      }
    };
  }, [preview]);

  const closePreview = () => {
    if (preview?.objectUrl && typeof URL.revokeObjectURL === 'function') {
      URL.revokeObjectURL(preview.objectUrl);
    }
    setPreview(null);
  };

  const previewMut = useMutation({
    mutationFn: (artifact: Artifact) => fetchArtifactContent(artifact.id),
    onSuccess: (res, artifact) => {
      const objectUrl =
        typeof URL.createObjectURL === 'function' ? URL.createObjectURL(res.blob) : null;
      setPreview({
        artifact,
        contentType: res.contentType,
        filename: res.filename,
        text: res.text,
        objectUrl,
      });
    },
    onError: (err) => {
      emitToast(
        `Không thể đọc nội dung artifact: ${err instanceof Error ? err.message : String(err)}`,
        'error',
      );
    },
  });

  const revokeMut = useMutation({
    mutationFn: (artifactId: string) => revokeArtifact(artifactId),
    onSuccess: () => {
      emitToast('Đã thu hồi artifact.', 'success');
      void qc.invalidateQueries({ queryKey: ['factory-artifacts', factory.id] });
    },
    onError: (err) => {
      emitToast(
        `Không thể thu hồi artifact: ${err instanceof Error ? err.message : String(err)}`,
        'error',
      );
    },
  });

  const purgeMut = useMutation({
    mutationFn: (artifactId: string) => purgeArtifact(artifactId),
    onSuccess: () => {
      setPurgeTarget(null);
      emitToast('Đã xóa vĩnh viễn artifact.', 'success');
      void qc.invalidateQueries({ queryKey: ['factory-artifacts', factory.id] });
    },
    onError: (err) => {
      setPurgeTarget(null);
      emitToast(
        `Không thể xóa vĩnh viễn artifact: ${err instanceof Error ? err.message : String(err)}`,
        'error',
      );
    },
  });

  // --- Workspace Spend Limits ---
  const validWorkspaceId =
    factory.workspace_id && factory.workspace_id !== '*' ? factory.workspace_id : '';

  const spendLimitsQuery = useQuery({
    queryKey: ['workspace-spend-limits', validWorkspaceId],
    queryFn: () => getWorkspaceSpendLimits(validWorkspaceId),
    enabled: validWorkspaceId !== '',
    retry: false,
  });

  const [deptId, setDeptId] = useState('');
  const [sharedLimitUsd, setSharedLimitUsd] = useState('0');
  const [defaultLimitUsd, setDefaultLimitUsd] = useState('0');
  const [period, setPeriod] = useState<SpendLimitPeriod>('month');
  const [overrideRows, setOverrideRows] = useState<OverrideRow[]>([]);
  const [spendError, setSpendError] = useState<string | null>(null);

  useEffect(() => {
    if (!spendLimitsQuery.data) return;
    const p = spendLimitsQuery.data;
    setDeptId(p.dept_id ?? '');
    setSharedLimitUsd(String(p.shared_limit_usd ?? 0));
    setDefaultLimitUsd(String(p.default_limit_usd ?? 0));
    setPeriod(p.period || 'month');
    const rows = Object.entries(p.overrides ?? {}).map(([principal_id, ov]) => ({
      principal_id,
      mode: ov.mode,
      limit_usd: ov.limit_usd !== undefined ? String(ov.limit_usd) : '0',
    }));
    setOverrideRows(rows);
  }, [spendLimitsQuery.data]);

  const spendMut = useMutation({
    mutationFn: () => {
      if (!validWorkspaceId) {
        throw new Error('Workspace không hợp lệ để cập nhật giới hạn chi tiêu.');
      }
      const shared = Number(sharedLimitUsd);
      const defLimit = Number(defaultLimitUsd);
      if (!Number.isFinite(shared) || shared < 0 || !Number.isFinite(defLimit) || defLimit < 0) {
        throw new Error('Giới hạn USD phải là số >= 0.');
      }
      const overrides: Record<string, SpendLimitOverride> = {};
      for (const row of overrideRows) {
        const pid = row.principal_id.trim();
        if (!pid) continue;
        const parsed = Number(row.limit_usd);
        if (row.mode === 'custom_limit' && (!Number.isFinite(parsed) || parsed < 0)) {
          throw new Error(`Giới hạn tùy chỉnh cho "${pid}" phải >= 0.`);
        }
        overrides[pid] =
          row.mode === 'custom_limit' ? { mode: row.mode, limit_usd: parsed } : { mode: row.mode };
      }
      return updateWorkspaceSpendLimits(validWorkspaceId, {
        dept_id: deptId.trim() || undefined,
        shared_limit_usd: shared,
        default_limit_usd: defLimit,
        period,
        overrides,
      });
    },
    onSuccess: () => {
      setSpendError(null);
      emitToast('Đã cập nhật giới hạn chi tiêu workspace.', 'success');
      void qc.invalidateQueries({ queryKey: ['workspace-spend-limits', validWorkspaceId] });
    },
    onError: (err) => {
      setSpendError(err instanceof Error ? err.message : String(err));
    },
  });

  return (
    <div className="space-y-6">
      {/* Quick Links + Embedded Metrics & Improvements */}
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h2 className="text-lg font-semibold">Chỉ số, Cải tiến &amp; Artifacts (F20)</h2>
          <p className="text-sm text-muted-foreground">
            Theo dõi hiệu suất nhà máy, đề xuất tự cải tiến, quản lý artifacts và hạn mức chi tiêu workspace.
          </p>
        </div>
        <div className="flex items-center gap-2 text-xs">
          <Link
            to={`/admin/factories/${factory.id}/metrics`}
            className="rounded-md border border-border px-2.5 py-1 hover:bg-muted"
          >
            Trang Metrics riêng
          </Link>
          <Link
            to={`/admin/factories/${factory.id}/improvements`}
            className="rounded-md border border-border px-2.5 py-1 hover:bg-muted"
          >
            Trang Improvements riêng
          </Link>
        </div>
      </div>

      <div className="grid gap-6 xl:grid-cols-2">
        <Card>
          <CardContent className="pt-6">
            <FactoryMetrics factoryId={factory.id} embedded />
          </CardContent>
        </Card>
        <Card>
          <CardContent className="pt-6">
            <FactoryImprovements factoryId={factory.id} embedded />
          </CardContent>
        </Card>
      </div>

      {/* Section 2: Artifacts */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Quản lý Artifacts</CardTitle>
          <CardDescription>
            Tải lên văn bản/JSON, tệp nhị phân hoặc liên kết PR/Preview; xem trước, thu hồi và xóa vĩnh viễn.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-5">
          {/* Upload Artifact Form */}
          <form
            noValidate
            className="rounded-md border border-border p-4 space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              uploadMut.mutate();
            }}
          >
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <h3 className="text-sm font-semibold">Tải lên Artifact mới</h3>
              <div className="flex gap-1.5">
                {(['text', 'link', 'file'] as const).map((m) => (
                  <Button
                    key={m}
                    type="button"
                    size="sm"
                    variant={uploadMode === m ? 'default' : 'outline'}
                    onClick={() => setUploadMode(m)}
                  >
                    {m === 'text' ? 'Text / JSON' : m === 'link' ? 'Liên kết URL' : 'Tải tệp (Multipart)'}
                  </Button>
                ))}
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="art-kind">Loại Artifact</Label>
                <select
                  id="art-kind"
                  className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                  value={kind}
                  onChange={(e) => handleKindChange(e.target.value as ArtifactKind)}
                >
                  {ARTIFACT_KINDS.map((k) => (
                    <option key={k.value} value={k.value}>
                      {k.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="art-title">Tiêu đề *</Label>
                <Input
                  id="art-title"
                  placeholder="Báo cáo kiểm thử hoặc ảnh chụp..."
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="art-desc">Mô tả</Label>
                <Input
                  id="art-desc"
                  placeholder="Mô tả ngắn (tùy chọn)"
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                />
              </div>

              <div className="space-y-1">
                <Label htmlFor="art-wi-select">
                  Work Item ID {kind !== 'pr_link' ? '*' : '(hoặc nhập Improvement ID)'}
                </Label>
                <select
                  id="art-wi-select"
                  className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                  value={workItems.some((w) => w.id === workItemId) ? workItemId : ''}
                  onChange={(e) => setWorkItemId(e.target.value)}
                >
                  <option value="">-- Chọn Work Item hoặc nhập tay bên dưới --</option>
                  {workItems.map((w) => (
                    <option key={w.id} value={w.id}>
                      {w.title} ({w.id})
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-1">
                <Label htmlFor="art-wi-manual">Work Item ID (nhập tay)</Label>
                <Input
                  id="art-wi-manual"
                  placeholder="wi_..."
                  value={workItemId}
                  onChange={(e) => setWorkItemId(e.target.value)}
                />
              </div>

              <div className="space-y-1">
                <Label htmlFor="art-imp-id">Improvement ID (cho pr_link)</Label>
                <Input
                  id="art-imp-id"
                  placeholder="imp_..."
                  value={improvementId}
                  onChange={(e) => setImprovementId(e.target.value)}
                />
              </div>
            </div>

            {uploadMode === 'text' && (
              <div className="space-y-1">
                <Label htmlFor="art-content">Nội dung Text / Markdown / JSON *</Label>
                <textarea
                  id="art-content"
                  rows={4}
                  className="w-full rounded-md border border-border bg-background p-2 text-xs font-mono"
                  placeholder="# Báo cáo..."
                  value={textContent}
                  onChange={(e) => setTextContent(e.target.value)}
                />
              </div>
            )}

            {uploadMode === 'link' && (
              <div className="space-y-1">
                <Label htmlFor="art-url">URL liên kết *</Label>
                <Input
                  id="art-url"
                  placeholder="https://github.com/acme/demo-app/pull/42"
                  value={externalUrl}
                  onChange={(e) => setExternalUrl(e.target.value)}
                />
              </div>
            )}

            {uploadMode === 'file' && (
              <div className="space-y-1">
                <Label htmlFor="art-file">Chọn tệp *</Label>
                <Input
                  id="art-file"
                  type="file"
                  onChange={(e) => setSelectedFile(e.target.files?.[0] ?? null)}
                />
              </div>
            )}

            {uploadError && (
              <p role="alert" className="text-xs text-destructive">
                {uploadError}
              </p>
            )}

            <Button type="submit" disabled={uploadMut.isPending}>
              {uploadMut.isPending ? 'Đang tải lên…' : 'Tải lên Artifact'}
            </Button>
          </form>

          {/* Filter & Artifacts List */}
          <div className="flex flex-wrap items-end gap-3">
            <div className="space-y-1 min-w-[180px]">
              <Label htmlFor="art-filter-kind">Lọc theo loại</Label>
              <select
                id="art-filter-kind"
                className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                value={filterKind}
                onChange={(e) => setFilterKind(e.target.value)}
              >
                <option value="">Tất cả loại</option>
                {ARTIFACT_KINDS.map((k) => (
                  <option key={k.value} value={k.value}>
                    {k.value}
                  </option>
                ))}
              </select>
            </div>
            <div className="space-y-1 min-w-[200px]">
              <Label htmlFor="art-filter-wi">Lọc theo Work Item ID</Label>
              <Input
                id="art-filter-wi"
                placeholder="wi_..."
                value={filterWorkItemId}
                onChange={(e) => setFilterWorkItemId(e.target.value)}
              />
            </div>
            <DelayedLoadingStatus
              loading={artifactsQuery.isLoading}
              label="Đang tải artifacts…"
            />
          </div>

          {artifactsQuery.error && (
            <QueryErrorBanner resource="artifacts" error={artifactsQuery.error} />
          )}

          {artifacts.length === 0 && !artifactsQuery.isLoading ? (
            <EmptyState message="Chưa có artifact nào." />
          ) : (
            <div className="rounded-md border border-border overflow-x-auto">
              <table className="w-full text-xs">
                <thead className="bg-muted/50">
                  <tr>
                    <th className="text-left p-2">Tiêu đề / ID</th>
                    <th className="text-left p-2">Loại &amp; Kích thước</th>
                    <th className="text-left p-2">Work Item / Liên kết</th>
                    <th className="text-left p-2">Trạng thái</th>
                    <th className="text-right p-2">Hành động</th>
                  </tr>
                </thead>
                <tbody>
                  {artifacts.map((art) => {
                    const isPurged = Boolean(art.purged_at);
                    const isRevoked = Boolean(art.revoked_at);
                    const isActive = !isPurged && !isRevoked;
                    const isLink =
                      (art.kind === 'pr_link' || art.kind === 'preview_url') && Boolean(art.url);
                    return (
                      <tr key={art.id} className="border-t border-border">
                        <td className="p-2">
                          <div className="font-medium">{art.title}</div>
                          <div className="font-mono text-muted-foreground">{art.id}</div>
                        </td>
                        <td className="p-2">
                          <Badge variant="outline">{art.kind}</Badge>{' '}
                          <span className="text-muted-foreground">
                            {art.mime_type || '—'} · {formatBytes(art.size_bytes)}
                          </span>
                        </td>
                        <td className="p-2 font-mono">
                          {art.work_item_id || art.improvement_id || '—'}
                        </td>
                        <td className="p-2">
                          {isPurged ? (
                            <Badge variant="destructive">purged</Badge>
                          ) : isRevoked ? (
                            <Badge variant="warning">revoked</Badge>
                          ) : (
                            <Badge variant="success">active</Badge>
                          )}
                        </td>
                        <td className="p-2 text-right space-x-2 whitespace-nowrap">
                          {isLink ? (
                            <a
                              href={art.url}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted"
                            >
                              Mở liên kết
                            </a>
                          ) : (
                            isActive && (
                              <>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  onClick={() => setSandboxArtifact(art)}
                                >
                                  Sandbox Preview
                                </Button>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={previewMut.isPending}
                                  onClick={() => previewMut.mutate(art)}
                                >
                                  Xem trước / Tải về
                                </Button>
                              </>
                            )
                          )}
                          {isActive && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={revokeMut.isPending}
                              onClick={() => revokeMut.mutate(art.id)}
                            >
                              Thu hồi
                            </Button>
                          )}
                          {isActive && (
                            <Button
                              size="sm"
                              variant="destructive"
                              disabled={purgeMut.isPending}
                              onClick={() => setPurgeTarget(art)}
                            >
                              Xóa vĩnh viễn
                            </Button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {/* Inline Artifact Preview */}
          {preview && (
            <div className="rounded-md border border-border bg-muted/30 p-3 space-y-2">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="text-xs font-semibold">
                  Xem trước: {preview.artifact.title} ({preview.contentType})
                </div>
                <div className="flex items-center gap-2">
                  {preview.objectUrl && (
                    <a
                      href={preview.objectUrl}
                      download={preview.filename || `${preview.artifact.id}.bin`}
                      className="inline-flex items-center rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted"
                    >
                      Tải về tệp
                    </a>
                  )}
                  <Button size="sm" variant="ghost" onClick={closePreview}>
                    Đóng
                  </Button>
                </div>
              </div>
              {preview.text !== undefined ? (
                <pre className="whitespace-pre-wrap text-xs font-mono bg-background rounded border border-border p-2 max-h-80 overflow-auto">
                  {preview.text}
                </pre>
              ) : preview.contentType.startsWith('image/') && preview.objectUrl ? (
                <img
                  src={preview.objectUrl}
                  alt={preview.artifact.title}
                  className="max-h-80 rounded border border-border object-contain"
                />
              ) : (
                <p className="text-xs text-muted-foreground">
                  Định dạng nhị phân ({preview.contentType}). Nhấn &ldquo;Tải về tệp&rdquo; để lưu xuống máy.
                </p>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Section 3: Workspace Spend Limits */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">
            Giới hạn chi tiêu Workspace ({validWorkspaceId || 'Không xác định'})
          </CardTitle>
          <CardDescription>
            Cấu hình hạn mức dùng chung, hạn mức mặc định cho thành viên và ghi đè theo từng principal.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {!validWorkspaceId ? (
            <p className="text-sm text-muted-foreground">
              Workspace hiện tại là ký tự đại diện (&quot;*&quot;) hoặc chưa xác định — không thể chỉnh sửa hạn mức chi tiêu.
            </p>
          ) : (
            <>
              {spendLimitsQuery.error && (
                <QueryErrorBanner resource="spend-limits" error={spendLimitsQuery.error} />
              )}
              <form
                noValidate
                className="space-y-4"
                onSubmit={(e) => {
                  e.preventDefault();
                  spendMut.mutate();
                }}
              >
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                  <div className="space-y-1">
                    <Label htmlFor="spend-shared">Hạn mức chung (USD)</Label>
                    <Input
                      id="spend-shared"
                      type="number"
                      step="0.01"
                      min="0"
                      value={sharedLimitUsd}
                      onChange={(e) => setSharedLimitUsd(e.target.value)}
                    />
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="spend-default">Hạn mức mặc định (USD)</Label>
                    <Input
                      id="spend-default"
                      type="number"
                      step="0.01"
                      min="0"
                      value={defaultLimitUsd}
                      onChange={(e) => setDefaultLimitUsd(e.target.value)}
                    />
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="spend-period">Chu kỳ</Label>
                    <select
                      id="spend-period"
                      className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                      value={period}
                      onChange={(e) => setPeriod(e.target.value as SpendLimitPeriod)}
                    >
                      <option value="month">month (Theo tháng)</option>
                      <option value="week">week (Theo tuần)</option>
                    </select>
                  </div>
                  <div className="space-y-1">
                    <Label htmlFor="spend-dept">Mã phòng ban (dept_id)</Label>
                    <Input
                      id="spend-dept"
                      placeholder="eng-platform"
                      value={deptId}
                      onChange={(e) => setDeptId(e.target.value)}
                    />
                  </div>
                </div>

                {/* Overrides Editor */}
                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="text-sm font-medium">Ghi đè theo Principal (Overrides)</span>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() =>
                        setOverrideRows((prev) => [
                          ...prev,
                          { principal_id: '', mode: 'custom_limit', limit_usd: '50' },
                        ])
                      }
                    >
                      + Thêm ghi đè
                    </Button>
                  </div>
                  {overrideRows.length === 0 ? (
                    <p className="text-xs text-muted-foreground">
                      Chưa có ghi đè nào — mọi principal dùng hạn mức mặc định.
                    </p>
                  ) : (
                    <div className="space-y-2">
                      {overrideRows.map((row, idx) => (
                        <div
                          key={idx}
                          className="grid gap-2 sm:grid-cols-4 items-end rounded border border-border p-2"
                        >
                          <div className="space-y-1">
                            <Label htmlFor={`ov-pid-${idx}`}>Principal ID</Label>
                            <Input
                              id={`ov-pid-${idx}`}
                              placeholder="usr_alice"
                              value={row.principal_id}
                              onChange={(e) =>
                                setOverrideRows((prev) =>
                                  prev.map((item, i) =>
                                    i === idx ? { ...item, principal_id: e.target.value } : item,
                                  ),
                                )
                              }
                            />
                          </div>
                          <div className="space-y-1">
                            <Label htmlFor={`ov-mode-${idx}`}>Chế độ</Label>
                            <select
                              id={`ov-mode-${idx}`}
                              className="flex h-10 w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
                              value={row.mode}
                              onChange={(e) =>
                                setOverrideRows((prev) =>
                                  prev.map((item, i) =>
                                    i === idx
                                      ? { ...item, mode: e.target.value as SpendOverrideMode }
                                      : item,
                                  ),
                                )
                              }
                            >
                              <option value="use_default">use_default</option>
                              <option value="unlimited">unlimited</option>
                              <option value="custom_limit">custom_limit</option>
                            </select>
                          </div>
                          <div className="space-y-1">
                            <Label htmlFor={`ov-limit-${idx}`}>Hạn mức USD</Label>
                            <Input
                              id={`ov-limit-${idx}`}
                              type="number"
                              step="0.01"
                              min="0"
                              disabled={row.mode !== 'custom_limit'}
                              value={row.limit_usd}
                              onChange={(e) =>
                                setOverrideRows((prev) =>
                                  prev.map((item, i) =>
                                    i === idx ? { ...item, limit_usd: e.target.value } : item,
                                  ),
                                )
                              }
                            />
                          </div>
                          <div>
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              onClick={() =>
                                setOverrideRows((prev) => prev.filter((_, i) => i !== idx))
                              }
                            >
                              Xóa
                            </Button>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {spendError && (
                  <p role="alert" className="text-xs text-destructive">
                    {spendError}
                  </p>
                )}

                <Button type="submit" disabled={spendMut.isPending}>
                  {spendMut.isPending ? 'Đang lưu…' : 'Lưu giới hạn chi tiêu'}
                </Button>
              </form>
            </>
          )}
        </CardContent>
      </Card>

      <ArtifactPreviewModal
        open={sandboxArtifact !== null}
        artifactId={sandboxArtifact?.id ?? null}
        title={sandboxArtifact?.title}
        onClose={() => setSandboxArtifact(null)}
      />

      <ConfirmDialog
        open={purgeTarget !== null}
        title="Xác nhận xóa vĩnh viễn artifact"
        description={
          purgeTarget
            ? `Bạn có chắc chắn muốn xóa vĩnh viễn artifact "${purgeTarget.title}" (${purgeTarget.id})? Hành động này không thể hoàn tác.`
            : ''
        }
        confirmLabel="Xóa vĩnh viễn"
        cancelLabel="Hủy"
        destructive
        onCancel={() => setPurgeTarget(null)}
        onConfirm={() => {
          if (purgeTarget) purgeMut.mutate(purgeTarget.id);
        }}
      />
    </div>
  );
}
