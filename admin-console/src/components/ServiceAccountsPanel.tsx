import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listFactories } from '~/api/factories';
import {
  assignServiceAccount,
  createServiceAccount,
  createServiceToken,
  listServiceAccounts,
  revokeServiceToken,
  rotateServiceToken,
  updateServiceAccount,
  type ServiceAccount,
  type ServiceToken,
} from '~/api/serviceAccounts';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const BLOCKED: Record<string, string> = {
  service_account_revoked: 'đã thu hồi',
  service_account_disabled: 'đang tắt',
  service_account_expired: 'đã hết hạn',
  service_account_suspended: 'đang bị đình chỉ',
};

const day = (at?: string) => (at ? new Date(at).toLocaleDateString() : '—');
const tokenLive = (k: ServiceToken) => !k.revoked_at && new Date(k.expires_at) > new Date();

/** Accounts that machines and unattended work act as (AG-21). */
export function ServiceAccountsPanel() {
  const qc = useQueryClient();
  const [workspace, setWorkspace] = useState('');
  const [name, setName] = useState('');
  const [limit, setLimit] = useState('');
  const [factory, setFactory] = useState('');
  const [scopes, setScopes] = useState<string[]>([]);
  const [secret, setSecret] = useState<string | null>(null);
  const [ending, setEnding] = useState<{ text: string; run: () => Promise<unknown> } | null>(null);

  const list = useQuery({
    queryKey: ['service-accounts', workspace],
    queryFn: () => listServiceAccounts(workspace || undefined),
    retry: false,
  });
  const ws = list.data?.workspace_id;
  const factories = useQuery({
    queryKey: ['factories', 'service-accounts', ws],
    queryFn: () => listFactories({ workspace_id: ws }),
    enabled: Boolean(ws),
    retry: false,
  });

  const act = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: (res) => {
      const issued = res as { token?: string | { token: string } } | undefined;
      const token = typeof issued?.token === 'object' ? issued.token.token : issued?.token;
      if (token) setSecret(token);
      void qc.invalidateQueries({ queryKey: ['service-accounts'] });
    },
    onError: (err: unknown) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const create = () =>
    act.mutate(async () => {
      const res = await createServiceAccount({
        workspace_id: ws,
        name: name.trim(),
        scopes,
        factory_id: factory || undefined,
        spend_limit_usd: limit.trim() === '' ? undefined : Number(limit),
      });
      setName('');
      setLimit('');
      setFactory('');
      setScopes([]);
      return res;
    });

  const accounts = list.data?.items ?? [];
  const factoryItems = factories.data?.items ?? [];
  const accountOf = (id: string) =>
    accounts.find((a) => a.assignments.some((x) => x.target_kind === 'factory' && x.target_id === id))?.id ?? '';
  // Runs and tables belong to the whole workspace.
  const allowed = (list.data?.scopes ?? []).filter((s) => !factory || !/^(run|data)\./.test(s));

  return (
    <section className="space-y-3" aria-label="Tài khoản dịch vụ">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">Tài khoản dịch vụ</h2>
        <Input
          aria-label="Workspace của tài khoản dịch vụ"
          placeholder={ws ?? 'workspace'}
          defaultValue=""
          className="h-8 w-52 text-xs"
          onBlur={(e) => setWorkspace(e.target.value.trim())}
        />
      </div>
      <p className="text-sm text-muted-foreground">
        Danh tính cho máy, tích hợp và việc chạy theo lịch. Tài khoản không vào được phần quản trị, không duyệt và không
        tạo tài khoản khác.
      </p>

      {secret ? (
        <div role="status" className="rounded-md border border-amber-500 p-3 text-sm space-y-2">
          <div>Chép token ngay bây giờ. Token chỉ hiện một lần này.</div>
          <code className="block break-all text-xs">{secret}</code>
          <Button size="sm" variant="outline" onClick={() => setSecret(null)}>
            Đã chép
          </Button>
        </div>
      ) : null}

      {list.error ? <QueryErrorBanner resource="service accounts" error={list.error} /> : null}
      {list.data ? (
        <div className="rounded-md border border-border p-3 space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <Input aria-label="Tên tài khoản dịch vụ" placeholder="Tên" value={name} onChange={(e) => setName(e.target.value)} className="h-8 w-48 text-xs" />
            <select
              aria-label="Chỉ cho factory"
              value={factory}
              onChange={(e) => {
                setFactory(e.target.value);
                if (e.target.value) setScopes((s) => s.filter((x) => !/^(run|data)\./.test(x)));
              }}
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            >
              <option value="">Cả workspace</option>
              {factoryItems.map((f) => (
                <option key={f.id} value={f.id}>
                  {f.name}
                </option>
              ))}
            </select>
            <Input aria-label="Hạn mức USD" type="number" min="0" placeholder="Hạn mức USD" value={limit} onChange={(e) => setLimit(e.target.value)} className="h-8 w-32 text-xs" />
            <Button size="sm" disabled={!name.trim() || act.isPending} onClick={create}>
              Tạo tài khoản
            </Button>
          </div>
          <div className="flex flex-wrap gap-3 text-xs">
            {allowed.map((s) => (
              <label key={s} className="flex items-center gap-1 font-mono">
                <input
                  type="checkbox"
                  checked={scopes.includes(s)}
                  onChange={(e) => setScopes((old) => (e.target.checked ? [...old, s] : old.filter((x) => x !== s)))}
                />
                {s}
              </label>
            ))}
          </div>
        </div>
      ) : null}

      {list.data && accounts.length === 0 ? <EmptyState message="Chưa có tài khoản dịch vụ nào." /> : null}
      {accounts.map((a) => (
        <AccountCard
          key={a.id}
          account={a}
          busy={act.isPending}
          run={(fn) => act.mutate(fn)}
          confirm={(text, run) => setEnding({ text, run })}
        />
      ))}

      {accounts.length > 0 && factoryItems.length > 0 ? (
        <div className="rounded-md border border-border p-3 space-y-2 text-sm">
          <div className="font-medium">Việc tự chạy (webhook, lịch, quét) của factory chạy dưới tên</div>
          {factoryItems.map((f) => (
            <label key={f.id} className="flex items-center gap-2 text-xs">
              <span className="w-48 truncate">{f.name}</span>
              <select
                aria-label={`Tài khoản chạy ${f.name}`}
                value={accountOf(f.id)}
                onChange={(e) => {
                  const account_id = e.target.value;
                  act.mutate(() => assignServiceAccount({ target_kind: 'factory', target_id: f.id, account_id }));
                }}
                className="h-8 rounded-md border border-border bg-background px-2 text-xs"
              >
                <option value="">Danh tính chung của hệ thống</option>
                {accounts
                  .filter((a) => (a.state !== 'revoked' && (!a.factory_id || a.factory_id === f.id)) || a.id === accountOf(f.id))
                  .map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                      {a.blocked ? ` (${BLOCKED[a.blocked] ?? a.blocked})` : ''}
                    </option>
                  ))}
              </select>
            </label>
          ))}
        </div>
      ) : null}

      <ConfirmDialog
        open={ending !== null}
        title="Thu hồi"
        description={ending?.text ?? ''}
        confirmLabel="Thu hồi"
        cancelLabel="Hủy"
        destructive
        onCancel={() => setEnding(null)}
        onConfirm={() => {
          if (ending) act.mutate(ending.run);
          setEnding(null);
        }}
      />
    </section>
  );
}

function AccountCard({
  account: a,
  busy,
  run,
  confirm,
}: {
  account: ServiceAccount;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => void;
  confirm: (text: string, fn: () => Promise<unknown>) => void;
}) {
  const ended = a.state === 'revoked';
  return (
    <div className="rounded-md border border-border p-3 space-y-2 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{a.name}</span>
        <code className="text-xs">{a.id}</code>
        {a.blocked ? <Badge variant="destructive">{BLOCKED[a.blocked] ?? a.blocked}</Badge> : <Badge variant="success">đang dùng được</Badge>}
        {a.factory_id ? <Badge variant="outline">{a.factory_id}</Badge> : null}
        {a.scopes.map((s) => (
          <Badge key={s} variant="secondary">
            {s}
          </Badge>
        ))}
      </div>
      <div className="text-xs text-muted-foreground">
        Đã chi {a.spent_usd.toFixed(2)} USD kỳ này
        {a.spend_limit_usd === null ? ', theo hạn mức chung của workspace' : ` trên ${a.spend_limit_usd.toFixed(2)} USD`}. Dùng lần cuối{' '}
        {day(a.last_used_at)}. Hết hạn {day(a.expires_at)}. Tạo bởi {a.created_by}.
      </div>
      {a.tokens.map((k) => (
        <div key={k.id} className="flex flex-wrap items-center gap-2 text-xs">
          <code>{k.prefix}…</code>
          <span>{k.name}</span>
          <span className="text-muted-foreground">
            {k.revoked_at ? `thu hồi ${day(k.revoked_at)}` : `hết hạn ${day(k.expires_at)}`}, dùng lần cuối {day(k.last_used_at)}
          </span>
          {tokenLive(k) && !ended ? (
            <>
              <Button size="sm" variant="outline" disabled={busy} aria-label={`Đổi token ${k.prefix}`} onClick={() => run(() => rotateServiceToken(a.id, k.id))}>
                Đổi token
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                aria-label={`Thu hồi token ${k.prefix}`}
                onClick={() => confirm(`Token ${k.prefix}… ngừng dùng được ngay.`, () => revokeServiceToken(a.id, k.id))}
              >
                Thu hồi
              </Button>
            </>
          ) : null}
        </div>
      ))}
      {!ended ? (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" disabled={busy} onClick={() => run(() => createServiceToken(a.id, {}))}>
            Tạo token (90 ngày)
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => run(() => updateServiceAccount(a.id, { state: a.state === 'active' ? 'disabled' : 'active' }))}
          >
            {a.state === 'active' ? 'Tắt' : 'Bật lại'}
          </Button>
          <Button
            size="sm"
            variant="destructive"
            disabled={busy}
            aria-label={`Thu hồi tài khoản ${a.name}`}
            onClick={() =>
              confirm(`${a.name}: mọi token ngừng dùng được và việc đang chờ dưới tên này sẽ không chạy. Không hoàn tác được.`, () =>
                updateServiceAccount(a.id, { state: 'revoked' }),
              )
            }
          >
            Thu hồi tài khoản
          </Button>
        </div>
      ) : null}
    </div>
  );
}
