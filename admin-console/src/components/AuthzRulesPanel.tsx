import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { addAuthzRule, deleteAuthzRule, listAuthzRules, type AuthzRule } from '~/api/authzRules';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const ACTIONS: Record<AuthzRule['action'], string> = { '*': 'xem và sửa', read: 'xem', write: 'sửa' };

/** Deny rules: who may not see or change a factory or a run (AG-22). */
export function AuthzRulesPanel() {
  const qc = useQueryClient();
  const [workspace, setWorkspace] = useState('ws_default');
  const [subject, setSubject] = useState('');
  const [type, setType] = useState<AuthzRule['resource_type']>('factory');
  const [resource, setResource] = useState('');
  const [action, setAction] = useState<AuthzRule['action']>('*');

  const list = useQuery({
    queryKey: ['authz-rules', workspace],
    queryFn: () => listAuthzRules(workspace),
    retry: false,
  });
  const act = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['authz-rules'] }),
    onError: (err: unknown) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const add = () =>
    act.mutate(async () => {
      await addAuthzRule(workspace, { subject: subject.trim(), resource_type: type, resource_id: resource.trim(), action });
      setSubject('');
      setResource('');
    });

  return (
    <section className="space-y-3" aria-label="Luật cấm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">Luật cấm</h2>
        <Input
          aria-label="Workspace của luật cấm"
          defaultValue={workspace}
          className="h-8 w-52 text-xs"
          onBlur={(e) => setWorkspace(e.target.value.trim() || 'ws_default')}
        />
      </div>
      <p className="text-sm text-muted-foreground">
        Cấm thắng mọi quyền khác, kể cả của admin. Người bị cấm không thấy factory, công việc và artifact của nó. Trang
        quản lý luật này không chịu luật, nên admin không tự khóa mình được.
        {list.data?.mode === 'observe' ? ' Đang ở chế độ quan sát: chỉ ghi log, chưa chặn.' : ''}
      </p>

      <div className="flex flex-wrap items-center gap-2 text-sm">
        <Input aria-label="Đối tượng bị cấm" placeholder="user, nhóm hoặc *" value={subject} onChange={(e) => setSubject(e.target.value)} className="h-8 w-48 text-xs" />
        <select aria-label="Loại tài nguyên" value={type} onChange={(e) => setType(e.target.value as AuthzRule['resource_type'])} className="h-8 rounded-md border border-border bg-background px-2 text-xs">
          <option value="factory">factory</option>
          <option value="run">run</option>
        </select>
        <Input aria-label="Mã tài nguyên" placeholder="fac_… hoặc *" value={resource} onChange={(e) => setResource(e.target.value)} className="h-8 w-64 text-xs" />
        <select aria-label="Hành động bị cấm" value={action} onChange={(e) => setAction(e.target.value as AuthzRule['action'])} className="h-8 rounded-md border border-border bg-background px-2 text-xs">
          {Object.entries(ACTIONS).map(([v, label]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </select>
        <Button size="sm" disabled={!subject.trim() || !resource.trim() || act.isPending} onClick={add}>
          Thêm luật
        </Button>
      </div>

      {list.error ? <QueryErrorBanner resource="authz rules" error={list.error} /> : null}
      {list.data && list.data.items.length === 0 ? (
        <p className="text-sm text-muted-foreground">Chưa có luật nào: quyền theo đúng token của người dùng.</p>
      ) : null}
      <ul className="divide-y divide-border rounded-md border border-border empty:hidden">
        {(list.data?.items ?? []).map((r) => (
          <li key={r.id} className="flex flex-wrap items-center justify-between gap-2 p-2 text-sm">
            <span>
              Cấm <code>{r.subject}</code> {ACTIONS[r.action]} {r.resource_type} <code>{r.resource_id}</code>
            </span>
            <Button size="sm" variant="outline" disabled={act.isPending} onClick={() => act.mutate(() => deleteAuthzRule(workspace, r.id))}>
              Bỏ luật
            </Button>
          </li>
        ))}
      </ul>
    </section>
  );
}
