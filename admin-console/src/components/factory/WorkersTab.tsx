import { type FormEvent, useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  type CustomProviderSpec,
  type FactoryDetail,
  getWorkerPersona,
  listFactoryWorkers,
  updateWorkerPersona,
  validateWorkerImport,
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
import { DEFAULT_WORKER_IMPORT_SPEC } from '~/lib/factoryTemplates';
import { SkillStudioPanel } from '~/components/factory/SkillStudioPanel';

const MAX_PERSONA_BYTES = 64 * 1024;
const WORKER_NAME_REGEX = /^[A-Za-z0-9_-]{1,128}$/;

function utf8ByteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

export function WorkersTab({ factory }: { factory: FactoryDetail }) {
  const queryClient = useQueryClient();

  // Worker filters
  const [roleFilter, setRoleFilter] = useState('');
  const [searchQ, setSearchQ] = useState('');

  // Worker import validation form
  const [sourcePath, setSourcePath] = useState(DEFAULT_WORKER_IMPORT_SPEC.source_path);
  const [fieldsText, setFieldsText] = useState(
    (DEFAULT_WORKER_IMPORT_SPEC.fields ?? []).join(', '),
  );
  const [customProviderJson, setCustomProviderJson] = useState('');
  const [importValidationResult, setImportValidationResult] = useState<{
    ok: boolean;
    source_path?: string;
    error?: string;
  } | null>(null);
  const [importError, setImportError] = useState<string | null>(null);

  // Persona editor
  const [selectedWorkerName, setSelectedWorkerName] = useState<string | null>(null);
  const [soulText, setSoulText] = useState('');
  const [memoryText, setMemoryText] = useState('');
  const [personaError, setPersonaError] = useState<string | null>(null);

  const workersQuery = useQuery({
    queryKey: ['factory-workers', factory.id, roleFilter, searchQ],
    queryFn: () =>
      listFactoryWorkers({
        factory_id: factory.id,
        role: roleFilter.trim() || undefined,
        q: searchQ.trim() || undefined,
      }),
  });

  const personaQuery = useQuery({
    queryKey: ['worker-persona', selectedWorkerName],
    queryFn: () => getWorkerPersona(selectedWorkerName!),
    enabled: Boolean(selectedWorkerName),
  });

  useEffect(() => {
    if (!personaQuery.data) return;
    setSoulText(personaQuery.data.soul ?? '');
    setMemoryText(personaQuery.data.memory ?? '');
    setPersonaError(null);
  }, [personaQuery.data]);

  const validateImportMutation = useMutation({
    mutationFn: async () => {
      const trimmedPath = sourcePath.trim();
      if (!trimmedPath) {
        throw new Error('Vui lòng nhập source_path của worker.');
      }
      const fields = fieldsText
        .split(',')
        .map((f) => f.trim())
        .filter(Boolean);
      let customProvider: CustomProviderSpec | undefined;
      if (customProviderJson.trim()) {
        try {
          customProvider = JSON.parse(customProviderJson.trim()) as CustomProviderSpec;
        } catch {
          throw new Error('JSON cho custom_provider không hợp lệ.');
        }
      }
      return validateWorkerImport({
        source_path: trimmedPath,
        fields: fields.length > 0 ? fields : undefined,
        custom_provider: customProvider,
      });
    },
    onSuccess: (res) => {
      setImportError(null);
      setImportValidationResult(res);
      if (res.ok) {
        emitToast('Đặc tả import worker hợp lệ.', 'success');
      } else {
        emitToast(`Đặc tả import không hợp lệ: ${res.error ?? 'Lỗi'}`, 'error');
      }
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setImportError(msg);
      setImportValidationResult(null);
    },
  });

  const savePersonaMutation = useMutation({
    mutationFn: async () => {
      if (!selectedWorkerName) throw new Error('Chưa chọn worker.');
      if (!WORKER_NAME_REGEX.test(selectedWorkerName)) {
        throw new Error('Tên worker không hợp lệ (chỉ hỗ trợ chữ, số, _, - tối đa 128 ký tự).');
      }
      if (utf8ByteLength(soulText) > MAX_PERSONA_BYTES) {
        throw new Error('Nội dung SOUL.md vượt quá giới hạn 64 KiB.');
      }
      if (utf8ByteLength(memoryText) > MAX_PERSONA_BYTES) {
        throw new Error('Nội dung MEMORY.md vượt quá giới hạn 64 KiB.');
      }
      return updateWorkerPersona(selectedWorkerName, {
        soul: soulText,
        memory: memoryText,
      });
    },
    onSuccess: () => {
      setPersonaError(null);
      emitToast(`Đã lưu Persona cho worker ${selectedWorkerName}.`, 'success');
      void queryClient.invalidateQueries({ queryKey: ['worker-persona', selectedWorkerName] });
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setPersonaError(msg);
      emitToast(`Lưu Persona thất bại: ${msg}`, 'error');
    },
  });

  const handleValidateImportSubmit = (e: FormEvent) => {
    e.preventDefault();
    validateImportMutation.mutate();
  };

  const handleSavePersonaSubmit = (e: FormEvent) => {
    e.preventDefault();
    savePersonaMutation.mutate();
  };

  const workers = workersQuery.data?.items ?? [];
  const soulBytes = utf8ByteLength(soulText);
  const memoryBytes = utf8ByteLength(memoryText);
  const personaOverLimit = soulBytes > MAX_PERSONA_BYTES || memoryBytes > MAX_PERSONA_BYTES;
  const workerNameInvalid =
    Boolean(selectedWorkerName) && !WORKER_NAME_REGEX.test(selectedWorkerName!);

  return (
    <div className="space-y-6">
      {/* Effective Workers List */}
      <Card>
        <CardHeader className="pb-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div>
              <CardTitle className="text-lg">Danh sách Workers hiệu lực</CardTitle>
              <CardDescription>
                Cấu hình worker đã được tổng hợp từ định nghĩa đang hoạt động của nhà máy.
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <DelayedLoadingStatus loading={workersQuery.isFetching} label="Đang tải…" />
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void workersQuery.refetch()}
              >
                Làm mới
              </Button>
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-3">
            <div className="space-y-1">
              <Label htmlFor="workers-filter-role" className="text-xs text-muted-foreground">
                Lọc theo vai trò (role)
              </Label>
              <Input
                id="workers-filter-role"
                placeholder="VD: foreman, implement, review"
                value={roleFilter}
                onChange={(e) => setRoleFilter(e.target.value)}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="workers-filter-q" className="text-xs text-muted-foreground">
                Tìm kiếm (q)
              </Label>
              <Input
                id="workers-filter-q"
                placeholder="Tìm theo tên hoặc mô tả worker..."
                value={searchQ}
                onChange={(e) => setSearchQ(e.target.value)}
              />
            </div>
          </div>
        </CardHeader>

        <CardContent>
          {workersQuery.error ? (
            <QueryErrorBanner resource="danh sách workers" error={workersQuery.error} />
          ) : workers.length === 0 && !workersQuery.isLoading ? (
            <EmptyState
              message="Không tìm thấy worker phù hợp."
              hint="Hãy kiểm tra bộ lọc hoặc áp dụng một snapshot định nghĩa có khai báo workers."
            />
          ) : (
            <div className="rounded-md border border-border overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="bg-muted/50 text-left">
                  <tr>
                    <th className="px-3 py-2">Tên / Vai trò</th>
                    <th className="px-3 py-2">Engine / Model</th>
                    <th className="px-3 py-2">Profile / Isolation</th>
                    <th className="px-3 py-2">Runner &amp; Labels</th>
                    <th className="px-3 py-2">Skills &amp; MCP</th>
                    <th className="px-3 py-2 text-right">Persona</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {workers.map((w) => {
                    const mcpKeys = Array.isArray(w.mcpServers)
                      ? w.mcpServers
                      : Object.keys(w.mcpServers ?? {});
                    const skillWarns = w.skillWarnings ?? [];
                    return (
                      <tr key={w.name}>
                        <td className="px-3 py-2.5 align-top">
                          <div className="font-medium">{w.name}</div>
                          <div className="mt-1">
                            <Badge variant="outline">{w.workerRole}</Badge>
                          </div>
                          {w.description ? (
                            <p className="text-xs text-muted-foreground mt-1 max-w-xs">
                              {w.description}
                            </p>
                          ) : null}
                        </td>
                        <td className="px-3 py-2.5 align-top text-xs space-y-1">
                          <div>
                            Engine: <strong>{w.engine ?? '—'}</strong>
                          </div>
                          <div>
                            Model: <code>{w.model ?? '—'}</code>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 align-top text-xs space-y-1">
                          <div>
                            Profile: <strong>{w.profile ?? '—'}</strong>
                          </div>
                          <div>
                            Isolation: <strong>{w.isolation ?? '—'}</strong>
                          </div>
                        </td>
                        <td className="px-3 py-2.5 align-top text-xs space-y-1">
                          <div>
                            Runner: <code>{w.runner ?? '—'}</code>
                          </div>
                          {w.runnerLabels && w.runnerLabels.length > 0 ? (
                            <div className="flex flex-wrap gap-1">
                              {w.runnerLabels.map((lbl) => (
                                <Badge key={lbl} variant="secondary">
                                  {lbl}
                                </Badge>
                              ))}
                            </div>
                          ) : null}
                        </td>
                        <td className="px-3 py-2.5 align-top text-xs space-y-1">
                          {w.skills.length > 0 ? (
                            <div className="flex flex-wrap gap-1">
                              {w.skills.map((sk) => (
                                <Badge key={`${sk.scope}-${sk.name}`} variant="outline">
                                  {sk.name} ({sk.scope})
                                </Badge>
                              ))}
                            </div>
                          ) : (
                            <span className="text-muted-foreground">Không có skills</span>
                          )}
                          {skillWarns.length > 0 ? (
                            <div className="flex flex-wrap gap-1">
                              {skillWarns.map((sw) => (
                                <Badge
                                  key={`${sw.engine}-${sw.skill_path}`}
                                  variant="warning"
                                  title={sw.message}
                                >
                                  W0530: {sw.skill_path}
                                </Badge>
                              ))}
                            </div>
                          ) : null}
                          {mcpKeys.length > 0 ? (
                            <div className="text-muted-foreground">
                              MCP: {mcpKeys.join(', ')}
                            </div>
                          ) : null}
                        </td>
                        <td className="px-3 py-2.5 align-top text-right">
                          <Button
                            type="button"
                            size="sm"
                            variant={selectedWorkerName === w.name ? 'default' : 'outline'}
                            onClick={() => setSelectedWorkerName(w.name)}
                          >
                            Chỉnh sửa Persona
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

      {/* Persona Editor Drawer / Panel */}
      {selectedWorkerName ? (
        <Card>
          <CardHeader className="pb-3">
            <div className="flex items-start justify-between gap-2 flex-wrap">
              <div>
                <CardTitle className="text-lg">
                  Persona Worker: <code>{selectedWorkerName}</code>
                </CardTitle>
                <CardDescription>
                  Chỉnh sửa tệp <code>SOUL.md</code> và <code>MEMORY.md</code> cho worker đã chọn.
                </CardDescription>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => setSelectedWorkerName(null)}
              >
                Đóng Persona
              </Button>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="rounded-md border border-border bg-muted/40 p-3 text-xs text-muted-foreground">
              Lưu ý: Persona được lưu <strong>toàn cục theo tên worker</strong> (khớp{' '}
              <code>^[A-Za-z0-9_-]&#123;1,128&#125;$</code>), dùng chung giữa các nhà máy có cùng
              tên worker. Giới hạn tối đa <strong>64 KiB</strong> (65.536 bytes) cho mỗi trường.
            </div>

            {personaQuery.isLoading ? (
              <p className="text-sm text-muted-foreground">Đang tải Persona…</p>
            ) : personaQuery.error ? (
              <QueryErrorBanner resource="Persona worker" error={personaQuery.error} />
            ) : (
              <form onSubmit={handleSavePersonaSubmit} className="space-y-4">
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between text-xs">
                      <Label htmlFor="persona-soul">SOUL.md</Label>
                      <span
                        className={
                          soulBytes > MAX_PERSONA_BYTES
                            ? 'text-destructive font-semibold'
                            : 'text-muted-foreground'
                        }
                      >
                        {soulBytes.toLocaleString('vi-VN')} / 65.536 bytes
                      </span>
                    </div>
                    <textarea
                      id="persona-soul"
                      rows={8}
                      className="flex w-full rounded-md border border-border bg-background px-3 py-2 font-mono text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      value={soulText}
                      onChange={(e) => setSoulText(e.target.value)}
                    />
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between text-xs">
                      <Label htmlFor="persona-memory">MEMORY.md</Label>
                      <span
                        className={
                          memoryBytes > MAX_PERSONA_BYTES
                            ? 'text-destructive font-semibold'
                            : 'text-muted-foreground'
                        }
                      >
                        {memoryBytes.toLocaleString('vi-VN')} / 65.536 bytes
                      </span>
                    </div>
                    <textarea
                      id="persona-memory"
                      rows={8}
                      className="flex w-full rounded-md border border-border bg-background px-3 py-2 font-mono text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      value={memoryText}
                      onChange={(e) => setMemoryText(e.target.value)}
                    />
                  </div>
                </div>

                {workerNameInvalid ? (
                  <p role="alert" className="text-xs text-destructive">
                    Tên worker không khớp định dạng ^[A-Za-z0-9_-]&#123;1,128&#125;$.
                  </p>
                ) : null}

                {personaError ? (
                  <p role="alert" className="text-xs text-destructive">
                    {personaError}
                  </p>
                ) : null}

                <Button
                  type="submit"
                  disabled={savePersonaMutation.isPending || personaOverLimit || workerNameInvalid}
                >
                  {savePersonaMutation.isPending ? 'Đang lưu…' : 'Lưu Persona'}
                </Button>
              </form>
            )}
          </CardContent>
        </Card>
      ) : null}

      {/* Worker Import Spec Validation Panel */}
      <Card>
        <CardHeader className="pb-3">
          <CardTitle className="text-lg">Kiểm tra Import Worker Spec</CardTitle>
          <CardDescription>
            Kiểm tra tính hợp lệ của đường dẫn nguồn, danh sách trường và custom provider trước khi
            nạp worker.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleValidateImportSubmit} className="space-y-4">
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <div className="space-y-1.5">
                <Label htmlFor="import-source-path">Đường dẫn nguồn (source_path)</Label>
                <Input
                  id="import-source-path"
                  value={sourcePath}
                  onChange={(e) => setSourcePath(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="import-fields">Các trường (fields, phân cách bằng dấu phẩy)</Label>
                <Input
                  id="import-fields"
                  value={fieldsText}
                  onChange={(e) => setFieldsText(e.target.value)}
                />
              </div>
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="import-custom-provider">
                Cấu hình custom_provider JSON (tùy chọn)
              </Label>
              <textarea
                id="import-custom-provider"
                rows={3}
                className="flex w-full rounded-md border border-border bg-background px-3 py-2 font-mono text-xs placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                placeholder='{"id":"local-vllm","base_url":"http://127.0.0.1:8000/v1"}'
                value={customProviderJson}
                onChange={(e) => setCustomProviderJson(e.target.value)}
              />
            </div>

            {importError ? (
              <p role="alert" className="text-xs text-destructive">
                {importError}
              </p>
            ) : null}

            {importValidationResult ? (
              <div
                className={`rounded-md border p-3 text-xs ${
                  importValidationResult.ok
                    ? 'border-border bg-muted/40'
                    : 'border-destructive/40 bg-destructive/10 text-destructive'
                }`}
              >
                <div className="flex items-center gap-2">
                  <Badge variant={importValidationResult.ok ? 'success' : 'destructive'}>
                    {importValidationResult.ok ? 'Hợp lệ' : 'Không hợp lệ'}
                  </Badge>
                  {importValidationResult.source_path ? (
                    <code>{importValidationResult.source_path}</code>
                  ) : null}
                </div>
                {importValidationResult.error ? (
                  <p className="mt-1">{importValidationResult.error}</p>
                ) : null}
              </div>
            ) : null}

            <Button type="submit" variant="outline" disabled={validateImportMutation.isPending}>
              {validateImportMutation.isPending ? 'Đang kiểm tra…' : 'Kiểm tra Import Spec'}
            </Button>
          </form>
        </CardContent>
      </Card>

      <SkillStudioPanel
        factoryId={factory.id}
        workspaceId={factory.workspace_id}
        workerName={selectedWorkerName}
      />
    </div>
  );
}
