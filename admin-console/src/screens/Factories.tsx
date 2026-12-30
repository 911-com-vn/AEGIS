import { useDeferredValue, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError } from '~/api/client';
import {
  createFactory,
  getActiveDefinitionId,
  listFactories,
  listFactoryTemplates,
  syncFactoryDefinition,
  type CreateFactoryInput,
  type Diagnostic,
  type FactoryFileInput,
  type FactorySource,
  type FactorySummary,
  type FactorySyncMode,
} from '~/api/factories';
import { listWorkspaces } from '~/api/workspaces';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import {
  buildStarterFiles,
  FACTORY_ALIAS_REGEX,
  slugifyFactoryAlias,
  type StarterPreset,
} from '~/lib/factoryTemplates';

type ManagedPresetChoice = StarterPreset | 'empty' | `server:${string}`;

const GIT_REPO_REGEX = /^github\.com:[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
const TEMPLATE_REPO_REGEX = /^[A-Za-z0-9][A-Za-z0-9_-]{0,38}\/[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$/;

interface ParsedFactoryError {
  headline: string;
  diagnostics: Diagnostic[];
}

function parseFactoryError(err: unknown): ParsedFactoryError {
  if (err instanceof ApiError) {
    const idx = err.message.indexOf('{');
    if (idx !== -1) {
      try {
        const parsed = JSON.parse(err.message.slice(idx)) as {
          error?: string;
          message?: string;
          validation?: { diagnostics?: Diagnostic[] };
          diagnostics?: Diagnostic[];
        };
        const code = parsed.error ?? '';
        const diagnostics = parsed.validation?.diagnostics ?? parsed.diagnostics ?? [];
        if (code === 'definition_invalid') {
          return {
            headline: 'Định nghĩa nhà máy không hợp lệ (definition_invalid). Vui lòng kiểm tra các lỗi bên dưới:',
            diagnostics,
          };
        }
        if (code === 'factory_alias_exists') {
          return {
            headline: 'Alias nhà máy đã tồn tại trong workspace này. Vui lòng chọn alias khác.',
            diagnostics: [],
          };
        }
        if (code === 'factory_alias_immutable') {
          return {
            headline: 'x-aegis.alias trong factory.yaml phải khớp với alias đã nhập.',
            diagnostics: [],
          };
        }
        if (code === 'git_repo_invalid') {
          return {
            headline: 'Địa chỉ kho Git không hợp lệ. Định dạng bắt buộc: github.com:owner/repo.',
            diagnostics: [],
          };
        }
        if (code === 'git_upstream_error') {
          return {
            headline: 'Không thể kết nối hoặc đồng bộ từ kho Git upstream.',
            diagnostics: [],
          };
        }
        if (code === 'not_git_backed') {
          return {
            headline: 'Nhà máy này không sử dụng nguồn Git.',
            diagnostics: [],
          };
        }
        if (code === 'forbidden' || err.status === 403) {
          return {
            headline: 'Bạn không có quyền thực hiện thao tác này (yêu cầu quyền quản trị/con người).',
            diagnostics: [],
          };
        }
        if (parsed.message) {
          return { headline: parsed.message, diagnostics };
        }
        if (code) {
          return { headline: `Lỗi API (${err.status}): ${code}`, diagnostics };
        }
      } catch {
        // Fallback to raw message below
      }
    }
    return { headline: `Lỗi yêu cầu (${err.status}): ${err.message}`, diagnostics: [] };
  }
  return {
    headline: err instanceof Error ? err.message : String(err),
    diagnostics: [],
  };
}

function truncateSha(sha?: string): string {
  if (!sha) return '—';
  return sha.length > 12 ? sha.slice(0, 12) : sha;
}

export default function Factories() {
  const qc = useQueryClient();

  const [workspaceFilter, setWorkspaceFilter] = useState<string>('');
  const [search, setSearch] = useState<string>('');
  const deferredSearch = useDeferredValue(search);
  const [sourceFilter, setSourceFilter] = useState<'all' | FactorySource>('all');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const [showCreate, setShowCreate] = useState(false);
  const [createdFactory, setCreatedFactory] = useState<FactorySummary | null>(null);

  // Form state
  const [workspaceId, setWorkspaceId] = useState<string>('');
  const [manualWorkspace, setManualWorkspace] = useState(false);
  const [name, setName] = useState('');
  const [alias, setAlias] = useState('');
  const [aliasEdited, setAliasEdited] = useState(false);
  const [description, setDescription] = useState('');
  const [source, setSource] = useState<FactorySource>('managed');
  const [syncMode, setSyncMode] = useState<FactorySyncMode>('manual');

  // Managed definition state
  const [preset, setPreset] = useState<ManagedPresetChoice>('standard');
  const [templateRepo, setTemplateRepo] = useState('');
  const [files, setFiles] = useState<FactoryFileInput[]>(() =>
    buildStarterFiles('standard', 'Starter Software Factory'),
  );
  const [selectedFilePath, setSelectedFilePath] = useState<string>('factory.yaml');
  const [filesDirty, setFilesDirty] = useState(false);

  // Git-backed state
  const [gitRepo, setGitRepo] = useState('');
  const [gitRef, setGitRef] = useState('main');
  const [gitPath, setGitPath] = useState('');
  const [syncAfterCreate, setSyncAfterCreate] = useState(false);

  // Errors & sync status
  const [formError, setFormError] = useState<ParsedFactoryError | null>(null);

  const workspacesQuery = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
  });

  const validWorkspaces = useMemo(
    () => (workspacesQuery.data?.items ?? []).filter((w) => w.id !== '*'),
    [workspacesQuery.data],
  );

  useEffect(() => {
    if (manualWorkspace || workspaceId) return;
    if (validWorkspaces.length === 0) return;
    const preferred = validWorkspaces.find((w) => w.id === 'ws_default') ?? validWorkspaces[0];
    setWorkspaceId(preferred.id);
  }, [validWorkspaces, manualWorkspace, workspaceId]);

  const factoriesQuery = useQuery({
    queryKey: ['factories', workspaceFilter],
    queryFn: () =>
      listFactories(workspaceFilter ? { workspace_id: workspaceFilter } : undefined),
  });

  const serverTemplatesQuery = useQuery({
    queryKey: ['factory-templates'],
    queryFn: listFactoryTemplates,
    staleTime: 60_000,
    retry: false,
  });
  const serverTemplates = serverTemplatesQuery.data?.items ?? [];
  const isServerTemplate = preset.startsWith('server:');

  const selectedFile = useMemo(
    () => files.find((f) => f.path === selectedFilePath) ?? files[0] ?? null,
    [files, selectedFilePath],
  );

  function reloadStarterFiles(nextPreset: StarterPreset, nextName: string) {
    const starter = buildStarterFiles(
      nextPreset,
      nextName.trim() ||
        (nextPreset === 'minimal' ? 'Minimal Software Factory' : 'Starter Software Factory'),
    );
    setFiles(starter);
    setSelectedFilePath((prev) =>
      starter.some((f) => f.path === prev) ? prev : starter[0]?.path ?? 'factory.yaml',
    );
    setFilesDirty(false);
  }

  function handleNameChange(nextName: string) {
    setName(nextName);
    if (!aliasEdited) {
      setAlias(nextName.trim() ? slugifyFactoryAlias(nextName) : '');
    }
    if (source === 'managed' && preset !== 'empty' && !preset.startsWith('server:') && !filesDirty) {
      reloadStarterFiles(preset as StarterPreset, nextName);
    }
  }

  function handlePresetChange(nextPreset: ManagedPresetChoice) {
    setPreset(nextPreset);
    if (nextPreset !== 'empty' && !nextPreset.startsWith('server:')) {
      reloadStarterFiles(nextPreset as StarterPreset, name);
    }
  }

  function handleFileContentChange(content: string) {
    if (!selectedFile) return;
    setFilesDirty(true);
    setFiles((prev) =>
      prev.map((f) => (f.path === selectedFile.path ? { ...f, content } : f)),
    );
  }

  function resetForm() {
    const preferred = validWorkspaces.find((w) => w.id === 'ws_default') ?? validWorkspaces[0];
    setWorkspaceId(preferred?.id ?? '');
    setManualWorkspace(false);
    setName('');
    setAlias('');
    setAliasEdited(false);
    setDescription('');
    setSource('managed');
    setSyncMode('manual');
    setPreset('standard');
    reloadStarterFiles('standard', '');
    setGitRepo('');
    setGitRef('main');
    setGitPath('');
    setSyncAfterCreate(false);
    setFormError(null);
  }

  const createMutation = useMutation({
    mutationFn: async () => {
      const trimmedWs = workspaceId.trim();
      const trimmedName = name.trim();
      const trimmedAlias = alias.trim();

      const payload: CreateFactoryInput = {
        workspace_id: trimmedWs,
        name: trimmedName,
        alias: trimmedAlias,
        ...(description.trim() ? { description: description.trim() } : {}),
        source,
        sync_mode: source === 'managed' ? 'manual' : syncMode,
      };

      if (source === 'managed') {
        if (preset.startsWith('server:')) {
          payload.template = preset.slice('server:'.length);
          payload.repository = templateRepo.trim();
        } else if (preset !== 'empty') {
          payload.definition = { files };
        }
      } else {
        payload.git = {
          repo: gitRepo.trim(),
          ref: gitRef.trim() || 'main',
          ...(gitPath.trim() ? { path: gitPath.trim() } : {}),
        };
      }

      const res = await createFactory(payload);
      let syncWarning: ParsedFactoryError | null = null;

      if (source === 'git' && syncAfterCreate) {
        try {
          const syncRes = await syncFactoryDefinition(res.factory.id, {
            ref: gitRef.trim() || undefined,
          });
          if (syncRes.changed && syncRes.applied === false && syncRes.validation) {
            syncWarning = {
              headline:
                'Đã tạo nhà máy Git, nhưng đồng bộ định nghĩa ngay sau khi tạo gặp lỗi xác thực:',
              diagnostics: syncRes.validation.diagnostics ?? [],
            };
          }
        } catch (syncErr) {
          const parsed = parseFactoryError(syncErr);
          syncWarning = {
            headline: `Đã tạo nhà máy Git, nhưng đồng bộ ngay thất bại: ${parsed.headline}`,
            diagnostics: parsed.diagnostics,
          };
        }
      }

      return { res, syncWarning };
    },
    onSuccess: ({ res, syncWarning }) => {
      qc.invalidateQueries({ queryKey: ['factories'] });
      setCreatedFactory(res.factory);
      if (syncWarning) {
        setFormError(syncWarning);
        emitToast(`Đã tạo nhà máy "${res.factory.name}", nhưng đồng bộ Git chưa áp dụng được.`, 'error');
        return;
      }
      setFormError(null);
      setShowCreate(false);
      emitToast(`Đã đăng ký nhà máy "${res.factory.name}" thành công.`, 'success');
      resetForm();
    },
    onError: (err) => {
      setFormError(parseFactoryError(err));
    },
  });

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setFormError(null);

    const trimmedWs = workspaceId.trim();
    const trimmedName = name.trim();
    const trimmedAlias = alias.trim();

    if (!trimmedWs || trimmedWs === '*') {
      setFormError({
        headline: 'Vui lòng chọn hoặc nhập workspace hợp lệ (không dùng "*").',
        diagnostics: [],
      });
      return;
    }
    if (!trimmedName) {
      setFormError({
        headline: 'Vui lòng nhập tên nhà máy.',
        diagnostics: [],
      });
      return;
    }
    if (!FACTORY_ALIAS_REGEX.test(trimmedAlias)) {
      setFormError({
        headline:
          'Alias không hợp lệ. Chỉ dùng chữ thường, số, gạch ngang (-) hoặc gạch dưới (_), dài 2–48 ký tự và bắt đầu bằng chữ hoặc số.',
        diagnostics: [],
      });
      return;
    }
    if (source === 'git' && !GIT_REPO_REGEX.test(gitRepo.trim())) {
      setFormError({
        headline: 'Kho Git phải theo định dạng github.com:owner/repo (ví dụ: github.com:acme/demo-app).',
        diagnostics: [],
      });
      return;
    }
    if (source === 'managed' && isServerTemplate && !TEMPLATE_REPO_REGEX.test(templateRepo.trim())) {
      setFormError({
        headline: 'Repository bắt buộc cho template server theo định dạng owner/name (ví dụ: acme/demo-app).',
        diagnostics: [],
      });
      return;
    }
    if (source === 'managed' && preset !== 'empty' && !isServerTemplate && files.length === 0) {
      setFormError({
        headline: 'Bộ định nghĩa starter không được rỗng.',
        diagnostics: [],
      });
      return;
    }

    createMutation.mutate();
  }

  const items = factoriesQuery.data?.items ?? [];

  const filteredItems = useMemo(() => {
    const q = deferredSearch.trim().toLowerCase();
    return items.filter((f) => {
      if (sourceFilter !== 'all' && f.source !== sourceFilter) return false;
      if (!q) return true;
      return (
        f.name.toLowerCase().includes(q) ||
        f.alias.toLowerCase().includes(q) ||
        f.id.toLowerCase().includes(q) ||
        (f.git?.repo ?? '').toLowerCase().includes(q)
      );
    });
  }, [items, deferredSearch, sourceFilter]);

  const kpis = useMemo(() => {
    let managed = 0;
    let git = 0;
    let active = 0;
    for (const f of filteredItems) {
      if (f.source === 'git') git += 1;
      else managed += 1;
      if (getActiveDefinitionId(f)) active += 1;
    }
    return { total: filteredItems.length, managed, git, active };
  }, [filteredItems]);

  useEffect(() => {
    setPage(1);
  }, [workspaceFilter, deferredSearch, sourceFilter, pageSize]);

  const totalPages = Math.max(1, Math.ceil(filteredItems.length / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedItems = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filteredItems.slice(start, start + pageSize);
  }, [filteredItems, safePage, pageSize]);

  return (
    <div className="w-full space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="font-mono text-2xl font-semibold tracking-tight">Nhà máy phần mềm</h1>
            <Badge variant="outline" className="tabular-nums whitespace-nowrap">
              {filteredItems.length} nhà máy
            </Badge>
          </div>
          <p className="text-sm text-muted-foreground">
            Quản lý danh sách nhà máy phần mềm (OFS v0.2.0), định nghĩa, worker, đánh giá và tự động hóa.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <DelayedLoadingStatus
            loading={factoriesQuery.isLoading || factoriesQuery.isFetching}
            label="Đang tải nhà máy…"
          />
          <Button
            type="button"
            onClick={() => {
              setFormError(null);
              setShowCreate((v) => !v);
            }}
          >
            {showCreate ? 'Đóng biểu mẫu' : '+ Tạo Nhà máy'}
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs uppercase tracking-wider text-muted-foreground">Tổng số</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums">{kpis.total}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs uppercase tracking-wider text-muted-foreground">Managed</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums">{kpis.managed}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs uppercase tracking-wider text-muted-foreground">Git-backed</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums">{kpis.git}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs uppercase tracking-wider text-muted-foreground">Có snapshot active</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums">{kpis.active}</div>
        </div>
      </div>

      <div className="flex flex-wrap items-end gap-3 rounded-lg border border-border bg-card p-3">
        <div className="flex-1 min-w-[220px] space-y-1">
          <label htmlFor="factories-search" className="text-xs font-medium text-muted-foreground">
            Tìm kiếm
          </label>
          <Input
            id="factories-search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Tên, alias, ID hoặc repo Git…"
            className="h-9 text-xs"
          />
        </div>
        <div className="space-y-1">
          <label htmlFor="factories-ws-filter" className="text-xs font-medium text-muted-foreground">
            Lọc theo workspace
          </label>
          <select
            id="factories-ws-filter"
            className="block h-9 rounded-md border border-border bg-background px-2.5 text-xs text-foreground"
            value={workspaceFilter}
            onChange={(e) => setWorkspaceFilter(e.target.value)}
          >
            <option value="">Tất cả workspace</option>
            {validWorkspaces.map((w) => (
              <option key={w.id} value={w.id}>
                {w.display_name ? `${w.display_name} (${w.id})` : w.id}
              </option>
            ))}
          </select>
        </div>
        <div className="space-y-1">
          <label htmlFor="factories-source-filter" className="text-xs font-medium text-muted-foreground">
            Nguồn
          </label>
          <select
            id="factories-source-filter"
            aria-label="Lọc theo nguồn"
            className="block h-9 rounded-md border border-border bg-background px-2.5 text-xs text-foreground"
            value={sourceFilter}
            onChange={(e) => setSourceFilter(e.target.value as 'all' | FactorySource)}
          >
            <option value="all">Tất cả nguồn</option>
            <option value="managed">Managed</option>
            <option value="git">Git-backed</option>
          </select>
        </div>
        {search || workspaceFilter || sourceFilter !== 'all' ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-9 text-xs"
            onClick={() => {
              setSearch('');
              setWorkspaceFilter('');
              setSourceFilter('all');
            }}
          >
            Xóa lọc
          </Button>
        ) : null}
      </div>

      {createdFactory ? (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-muted/40 px-4 py-3 text-sm"
        >
          <div>
            <span className="font-medium">Đã tạo nhà máy mới:</span>{' '}
            <span>{createdFactory.name}</span>{' '}
            <code className="rounded bg-muted px-1.5 py-0.5 text-xs">{createdFactory.alias}</code>
          </div>
          <div className="flex items-center gap-2">
            <Button asChild size="sm">
              <Link to={`/admin/factories/${createdFactory.id}`}>Mở chi tiết nhà máy</Link>
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => setCreatedFactory(null)}
            >
              Ẩn
            </Button>
          </div>
        </div>
      ) : null}

      {showCreate ? (
        <Card>
          <CardHeader>
            <CardTitle>Đăng ký Nhà máy mới</CardTitle>
            <CardDescription>
              Khởi tạo từ template chuẩn Open Factory Spec v0.2.0 (Managed) hoặc kết nối kho Git.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleSubmit} className="space-y-4">
              <div className="grid gap-4 md:grid-cols-2">
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between">
                    <Label htmlFor="factory-workspace">Workspace</Label>
                    <button
                      type="button"
                      className="text-xs text-primary underline"
                      onClick={() => setManualWorkspace((m) => !m)}
                    >
                      {manualWorkspace ? 'Chọn từ danh sách' : 'Nhập tay workspace ID'}
                    </button>
                  </div>
                  {manualWorkspace || validWorkspaces.length === 0 ? (
                    <Input
                      id="factory-workspace"
                      value={workspaceId}
                      onChange={(e) => setWorkspaceId(e.target.value)}
                      placeholder="ws_default"
                    />
                  ) : (
                    <select
                      id="factory-workspace"
                      className="flex h-10 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground"
                      value={workspaceId}
                      onChange={(e) => setWorkspaceId(e.target.value)}
                    >
                      {validWorkspaces.map((w) => (
                        <option key={w.id} value={w.id}>
                          {w.display_name ? `${w.display_name} (${w.id})` : w.id}
                        </option>
                      ))}
                    </select>
                  )}
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="factory-name">Tên nhà máy</Label>
                  <Input
                    id="factory-name"
                    value={name}
                    onChange={(e) => handleNameChange(e.target.value)}
                    placeholder="Ví dụ: Nhà máy Backend Core"
                  />
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="factory-alias">Alias (định danh duy nhất)</Label>
                  <Input
                    id="factory-alias"
                    value={alias}
                    onChange={(e) => {
                      setAliasEdited(true);
                      setAlias(e.target.value);
                    }}
                    placeholder="nha-may-backend-core"
                  />
                  <p className="text-xs text-muted-foreground">
                    2–48 ký tự gồm chữ thường, số, gạch ngang (-) hoặc gạch dưới (_).
                  </p>
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="factory-description">Mô tả (tuỳ chọn)</Label>
                  <Input
                    id="factory-description"
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Mô tả ngắn gọn về phạm vi và mục tiêu của nhà máy"
                  />
                </div>
              </div>

              <div className="space-y-2">
                <Label>Chế độ nguồn định nghĩa</Label>
                <div className="flex flex-wrap gap-2">
                  <Button
                    type="button"
                    variant={source === 'managed' ? 'default' : 'outline'}
                    size="sm"
                    onClick={() => {
                      setSource('managed');
                      setSyncMode('manual');
                      setFormError(null);
                    }}
                  >
                    Managed (Quản lý trực tiếp)
                  </Button>
                  <Button
                    type="button"
                    variant={source === 'git' ? 'default' : 'outline'}
                    size="sm"
                    onClick={() => {
                      setSource('git');
                      setFormError(null);
                    }}
                  >
                    Git-backed (Đồng bộ từ Git)
                  </Button>
                </div>
              </div>

              {source === 'managed' ? (
                <div className="space-y-3 rounded-md border border-border bg-muted/20 p-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="space-y-1">
                      <Label htmlFor="factory-preset">Bộ định nghĩa khởi tạo (OFS v0.2.0)</Label>
                      <select
                        id="factory-preset"
                        className="flex h-9 rounded-md border border-border bg-background px-3 text-sm text-foreground"
                        value={preset}
                        onChange={(e) => handlePresetChange(e.target.value as ManagedPresetChoice)}
                      >
                        <option value="standard">Template Chuẩn (F15–F20)</option>
                        <option value="minimal">Template Tối giản</option>
                        {serverTemplates.map((tpl) => (
                          <option key={tpl.id} value={`server:${tpl.id}`}>
                            [Server F16-Δ9] {tpl.name}
                          </option>
                        ))}
                        <option value="empty">Chưa áp dụng definition (Tạo trống)</option>
                      </select>
                    </div>

                    {preset !== 'empty' && !isServerTemplate ? (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => reloadStarterFiles(preset as StarterPreset, name)}
                      >
                        Nạp lại template
                      </Button>
                    ) : null}
                  </div>

                  {isServerTemplate ? (
                    <div className="space-y-2 rounded-md border border-border bg-background p-3">
                      <p className="text-xs text-muted-foreground">
                        {serverTemplates.find((tpl) => `server:${tpl.id}` === preset)?.description}
                      </p>
                      <div className="space-y-1 max-w-md">
                        <Label htmlFor="factory-template-repo">Repository (owner/name)</Label>
                        <Input
                          id="factory-template-repo"
                          placeholder="acme/demo-app"
                          value={templateRepo}
                          onChange={(e) => setTemplateRepo(e.target.value)}
                        />
                      </div>
                    </div>
                  ) : preset === 'empty' ? (
                    <p className="text-xs text-muted-foreground">
                      Nhà máy sẽ được đăng ký ở trạng thái chưa có snapshot active. Bạn có thể Validate và Apply định nghĩa sau trong tab Định nghĩa.
                    </p>
                  ) : (
                    <div className="grid gap-3 md:grid-cols-4">
                      <div className="space-y-1 md:col-span-1">
                        <p className="text-xs font-medium text-muted-foreground tabular-nums">
                          Danh sách tệp ({files.length})
                        </p>
                        <div className="max-h-72 space-y-1 overflow-y-auto rounded-md border border-border bg-background p-1.5">
                          {files.map((f) => {
                            const active = selectedFile?.path === f.path;
                            return (
                              <button
                                key={f.path}
                                type="button"
                                onClick={() => setSelectedFilePath(f.path)}
                                className={`w-full truncate rounded px-2 py-1 text-left font-mono text-xs ${
                                  active
                                    ? 'bg-primary text-primary-foreground'
                                    : 'text-foreground hover:bg-muted'
                                }`}
                                title={f.path}
                              >
                                {f.path}
                              </button>
                            );
                          })}
                        </div>
                      </div>

                      <div className="space-y-1 md:col-span-3">
                        <Label htmlFor="factory-file-editor">
                          Nội dung tệp: <code className="font-mono">{selectedFile?.path}</code>
                        </Label>
                        <textarea
                          id="factory-file-editor"
                          aria-label="Nội dung tệp định nghĩa"
                          className="min-h-72 w-full rounded-md border border-border bg-background p-3 font-mono text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                          value={selectedFile?.content ?? ''}
                          onChange={(e) => handleFileContentChange(e.target.value)}
                        />
                      </div>
                    </div>
                  )}
                </div>
              ) : (
                <div className="space-y-3 rounded-md border border-border bg-muted/20 p-4">
                  <div className="grid gap-4 md:grid-cols-3">
                    <div className="space-y-1.5 md:col-span-2">
                      <Label htmlFor="factory-git-repo">Kho Git (github.com:owner/repo)</Label>
                      <Input
                        id="factory-git-repo"
                        value={gitRepo}
                        onChange={(e) => setGitRepo(e.target.value)}
                        placeholder="github.com:acme/demo-app"
                      />
                    </div>

                    <div className="space-y-1.5">
                      <Label htmlFor="factory-git-sync-mode">Chế độ đồng bộ</Label>
                      <select
                        id="factory-git-sync-mode"
                        className="flex h-10 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground"
                        value={syncMode}
                        onChange={(e) => setSyncMode(e.target.value as FactorySyncMode)}
                      >
                        <option value="manual">Thủ công (manual)</option>
                        <option value="on_merge">Khi merge (on_merge)</option>
                      </select>
                    </div>

                    <div className="space-y-1.5">
                      <Label htmlFor="factory-git-ref">Nhánh / Ref</Label>
                      <Input
                        id="factory-git-ref"
                        value={gitRef}
                        onChange={(e) => setGitRef(e.target.value)}
                        placeholder="main"
                      />
                    </div>

                    <div className="space-y-1.5 md:col-span-2">
                      <Label htmlFor="factory-git-path">Thư mục con trong repo (tuỳ chọn)</Label>
                      <Input
                        id="factory-git-path"
                        value={gitPath}
                        onChange={(e) => setGitPath(e.target.value)}
                        placeholder="factories/core"
                      />
                    </div>
                  </div>

                  <label className="flex items-center gap-2 text-sm text-foreground">
                    <input
                      type="checkbox"
                      checked={syncAfterCreate}
                      onChange={(e) => setSyncAfterCreate(e.target.checked)}
                      className="h-4 w-4 rounded border-border"
                    />
                    <span>Đồng bộ định nghĩa Git ngay sau khi tạo</span>
                  </label>
                </div>
              )}

              {formError ? (
                <div
                  role="alert"
                  className="space-y-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive"
                >
                  <p className="font-medium">{formError.headline}</p>
                  {formError.diagnostics.length > 0 ? (
                    <ul className="space-y-1 font-mono text-xs">
                      {formError.diagnostics.map((d, idx) => {
                        const column = d.column ?? d.col ?? 0;
                        return (
                          <li key={`${d.path}-${d.line}-${column}-${idx}`}>
                            [{d.severity}] {d.code} tại {d.path}:{d.line}:{column} — {d.message}
                          </li>
                        );
                      })}
                    </ul>
                  ) : null}
                </div>
              ) : null}

              <div className="flex flex-wrap items-center justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => {
                    setShowCreate(false);
                    setFormError(null);
                  }}
                >
                  Hủy
                </Button>
                <Button type="submit" disabled={createMutation.isPending}>
                  {createMutation.isPending
                    ? 'Đang đăng ký…'
                    : source === 'git'
                      ? 'Đăng ký Nhà máy Git'
                      : preset === 'empty'
                        ? 'Đăng ký Nhà máy trống'
                        : 'Đăng ký & Áp dụng'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      ) : null}

      {factoriesQuery.error ? (
        <QueryErrorBanner resource="danh sách nhà máy" error={factoriesQuery.error} />
      ) : factoriesQuery.isLoading ? (
        <p className="text-sm text-muted-foreground">Đang tải danh sách nhà máy…</p>
      ) : filteredItems.length === 0 ? (
        <EmptyState
          message={
            items.length === 0
              ? 'Chưa có nhà máy phần mềm nào được đăng ký.'
              : 'Không có nhà máy nào khớp với bộ lọc hiện tại.'
          }
          hint={
            items.length === 0
              ? "Nhấn '+ Tạo Nhà máy' ở góc trên để khởi tạo từ template Open Factory Spec v0.2.0 hoặc kết nối kho Git."
              : 'Thử xóa bộ lọc hoặc đổi từ khóa tìm kiếm.'
          }
        />
      ) : (
        <div className="space-y-3">
          <div className="overflow-x-auto rounded-lg border border-border bg-card">
            <table className="w-full border-collapse text-xs">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                <tr>
                  <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Tên &amp; Alias</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Workspace</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Nguồn</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Snapshot đang hoạt động</th>
                  <th scope="col" className="px-3 py-2.5 text-right font-medium">Thao tác</th>
                </tr>
              </thead>
              <tbody>
                {pagedItems.map((f) => {
                  const activeDefId = getActiveDefinitionId(f);
                  return (
                    <tr key={f.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                      <td className="px-3 py-2.5 align-top whitespace-nowrap">
                        <code className="font-mono text-xs">{f.id}</code>
                      </td>
                      <td className="px-3 py-2.5 align-top">
                        <div className="font-medium text-foreground">{f.name}</div>
                        <div className="mt-0.5 text-xs text-muted-foreground">
                          <code className="font-mono">{f.alias}</code>
                        </div>
                      </td>
                      <td className="px-3 py-2.5 align-top">
                        <Badge variant="outline" className="whitespace-nowrap">{f.workspace_id}</Badge>
                      </td>
                      <td className="px-3 py-2.5 align-top">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant="secondary" className="whitespace-nowrap">
                            {f.source === 'git' ? 'Git' : 'Managed'}
                          </Badge>
                          <span className="text-xs text-muted-foreground">{f.sync_mode}</span>
                        </div>
                        {f.git?.repo ? (
                          <div className="mt-0.5 font-mono text-xs text-muted-foreground">
                            {f.git.repo}
                          </div>
                        ) : null}
                      </td>
                      <td className="px-3 py-2.5 align-top">
                        {activeDefId ? (
                          <div className="space-y-0.5">
                            <div className="flex items-center gap-1.5">
                              <Badge variant="default" className="tabular-nums whitespace-nowrap">seq #{f.active?.seq ?? '?'}</Badge>
                              <code className="font-mono text-xs text-muted-foreground tabular-nums">
                                {truncateSha(f.active?.sha256)}
                              </code>
                            </div>
                            <div className="text-xs text-muted-foreground">
                              <code className="font-mono">{activeDefId}</code>
                            </div>
                          </div>
                        ) : (
                          <Badge variant="outline" className="whitespace-nowrap">Chưa áp dụng</Badge>
                        )}
                      </td>
                      <td className="px-3 py-2.5 text-right align-top whitespace-nowrap">
                        <div className="inline-flex flex-wrap items-center justify-end gap-3">
                          <Link
                            className="font-medium text-primary underline"
                            to={`/admin/factories/${f.id}`}
                          >
                            Chi tiết
                          </Link>
                          <Link
                            className="text-primary underline"
                            to={`/admin/factories/${f.id}/metrics`}
                          >
                            Chỉ số
                          </Link>
                          <Link
                            className="text-primary underline"
                            to={`/admin/factories/${f.id}/improvements`}
                          >
                            Cải tiến
                          </Link>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <PaginationBar
            total={filteredItems.length}
            page={safePage}
            pageSize={pageSize}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
            locale="vi"
            ariaLabel="Phân trang danh sách nhà máy"
          />
        </div>
      )}
    </div>
  );
}
