import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  delegatePrincipalToken,
  listPrincipalTokens,
  revokePrincipalToken,
  updatePrincipalRolesTags,
} from '~/api/principals';
import { getApprovalAutoPolicy, setApprovalAutoPolicy } from '~/api/approvals';
import { listMCPAgentGrants, listMCPServers, setMCPAgentGrant } from '~/api/mcp';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { useFocusTrap } from '~/hooks/useFocusTrap';
import { PrincipalPermissionsPanel } from '~/components/PrincipalPermissionsPanel';
import { emitToast } from '~/components/ToastHost';
import { describeFlag } from '~/lib/flag_catalog';
import { t, type Locale } from '~/i18n/messages';
import type { Principal, RiskClass } from '~/api/types';

function formatTs(iso?: string): string {
  if (!iso || iso.startsWith('0001-01-01')) return '—';
  const ms = Date.parse(iso);
  return Number.isNaN(ms) ? '—' : new Date(ms).toLocaleString();
}

export function PrincipalDetailDrawer({
  principal,
  locale,
  onClose,
}: {
  principal: Principal | null;
  locale: Locale;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [ws, setWs] = useState('ws_default');
  const [scopesRaw, setScopesRaw] = useState('runs:read,runs:dispatch');
  const [riskClass, setRiskClass] = useState<RiskClass>('write.local');
  const [ttlHours, setTtlHours] = useState('2');
  const [maxDepth, setMaxDepth] = useState('2');
  const [parentTokenId, setParentTokenId] = useState('');
  const [issuedToken, setIssuedToken] = useState<string | null>(null);
  const [revokeTokenId, setRevokeTokenId] = useState<string | null>(null);
  const [rolesInput, setRolesInput] = useState((principal?.roles ?? []).join(', '));
  const [tagsInput, setTagsInput] = useState((principal?.tags ?? []).join(', '));

  useEffect(() => {
    setRolesInput((principal?.roles ?? []).join(', '));
    setTagsInput((principal?.tags ?? []).join(', '));
  }, [principal?.id, principal?.roles, principal?.tags]);

  const saveRolesTags = useMutation({
    mutationFn: () => {
      const roles = rolesInput.split(',').map((s) => s.trim()).filter(Boolean);
      const tags = tagsInput.split(',').map((s) => s.trim()).filter(Boolean);
      return updatePrincipalRolesTags(pid, roles, tags);
    },
    onSuccess: (updated) => {
      setRolesInput((updated.roles ?? []).join(', '));
      setTagsInput((updated.tags ?? []).join(', '));
      emitToast(`Updated roles & tags for ${pid}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const pid = principal?.id ?? '';
  const isAgent = principal?.kind === 'agent';

  const tokensQuery = useQuery({
    queryKey: ['principal-tokens', pid],
    queryFn: () => listPrincipalTokens(pid),
    enabled: Boolean(pid),
  });

  const mcpServersQuery = useQuery({
    queryKey: ['mcp-servers'],
    queryFn: listMCPServers,
    enabled: Boolean(pid) && isAgent,
    retry: false,
  });

  const mcpGrantsQuery = useQuery({
    queryKey: ['mcp-grants'],
    queryFn: listMCPAgentGrants,
    enabled: Boolean(pid) && isAgent,
    retry: false,
  });

  const autoPolicyQuery = useQuery({
    queryKey: ['approval-auto-policy', pid],
    queryFn: () => getApprovalAutoPolicy(pid),
    enabled: Boolean(pid) && isAgent,
    retry: false,
  });

  const toggleMcp = useMutation({
    mutationFn: ({ serverName, allowed }: { serverName: string; allowed: boolean }) =>
      setMCPAgentGrant(pid, serverName, allowed),
    onSuccess: (_res, vars) => {
      emitToast(`${pid} / ${vars.serverName}: ${vars.allowed ? 'allowed' : 'denied'}`, 'success');
      void qc.invalidateQueries({ queryKey: ['mcp-grants'] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const toggleAuto = useMutation({
    mutationFn: (autoApprove: boolean) => setApprovalAutoPolicy(pid, autoApprove),
    onSuccess: (res) => {
      emitToast(`${res.agent_id}: auto_approve=${res.auto_approve}`, 'success');
      void qc.invalidateQueries({ queryKey: ['approval-auto-policy', pid] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const issue = useMutation({
    mutationFn: () => {
      const ttlSeconds = Math.max(60, Math.min(86400, Math.round(Number(ttlHours || '2') * 3600)));
      const scope = scopesRaw
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      return delegatePrincipalToken(pid, {
        workspace_id: ws.trim() || 'ws_default',
        scope,
        risk_class: riskClass,
        ttl_seconds: ttlSeconds,
        max_depth: Math.max(1, Math.min(3, Number(maxDepth || '2'))),
        ...(parentTokenId.trim() ? { parent_token_id: parentTokenId.trim() } : {}),
      });
    },
    onSuccess: (res) => {
      setIssuedToken(res.token);
      emitToast(`Issued capability token ${res.record.token_id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principal-tokens', pid] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const revoke = useMutation({
    mutationFn: (tokenId: string) => revokePrincipalToken(pid, tokenId),
    onSuccess: (rec) => {
      setRevokeTokenId(null);
      emitToast(`Revoked token ${rec.token_id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principal-tokens', pid] });
    },
    onError: (err: unknown) => {
      setRevokeTokenId(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const trapRef = useFocusTrap<HTMLDivElement>(Boolean(principal), onClose);

  if (!principal) return null;

  const grantMap = new Map<string, boolean>();
  for (const g of mcpGrantsQuery.data?.items ?? []) {
    if (g.agent_id === pid) grantMap.set(g.server_name, g.allowed);
  }
  const servers = mcpServersQuery.data?.servers ?? [];
  const tokens = tokensQuery.data?.items ?? [];

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={`Principal ${principal.id}`}
      className="fixed inset-0 z-40 bg-black/40 flex justify-end"
      onClick={onClose}
    >
      <div
        ref={trapRef}
        tabIndex={-1}
        className="w-full max-w-2xl h-full overflow-y-auto bg-card text-card-foreground border-l border-border p-5 space-y-5 shadow-xl focus:outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-2">
          <div>
            <h2 className="text-lg font-semibold flex flex-wrap items-center gap-2">
              <code className="font-mono">{principal.id}</code>
              <Badge variant={isAgent ? 'warning' : 'secondary'}>{principal.kind}</Badge>
              {principal.suspended ? <Badge variant="destructive">suspended</Badge> : null}
            </h2>
            <p className="text-xs text-muted-foreground mt-0.5">
              {principal.display_name || '—'}
              {principal.email ? ` · ${principal.email}` : ''}
              {principal.dept_id ? ` · ${principal.dept_id}` : ''}
            </p>
          </div>
          <Button size="sm" variant="ghost" onClick={onClose}>
            {t(locale, 'principals.action.close')}
          </Button>
        </div>

        <div className="flex flex-wrap gap-3 text-xs">
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/runs">
            {t(locale, 'principals.drawer.runs_link')}
          </Link>
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/audit">
            {t(locale, 'principals.drawer.audit_link')}
          </Link>
          {isAgent ? (
            <Link
              className="underline text-muted-foreground hover:text-foreground"
              to="/admin/approvals?tab=policies"
            >
              {t(locale, 'principals.drawer.auto_policy')}
            </Link>
          ) : null}
        </div>

        {principal.suspended ? (
          <div className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs space-y-0.5">
            <div className="font-medium text-destructive">Suspended</div>
            <div>Reason: {principal.suspended_reason || '—'}</div>
            <div>By: {principal.suspended_by || '—'} · At: {formatTs(principal.suspended_at)}</div>
          </div>
        ) : null}

        <section className="space-y-1.5">
          <h3 className="text-sm font-medium">{t(locale, 'principals.col.flags')}</h3>
          <div className="flex flex-wrap gap-1.5">
            {principal.flags.length === 0 ? (
              <span className="text-xs text-muted-foreground">—</span>
            ) : (
              principal.flags.map((f) => (
                <Badge key={f} variant="secondary" title={describeFlag(f, locale) ?? undefined}>
                  {f}
                </Badge>
              ))
            )}
          </div>
        </section>

        {isAgent ? (
          <>
            <section className="space-y-2 rounded-md border border-border p-3">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-medium">{t(locale, 'principals.drawer.auto_policy')}</h3>
                <Button
                  size="sm"
                  variant={autoPolicyQuery.data?.auto_approve ? 'outline' : 'default'}
                  disabled={toggleAuto.isPending || autoPolicyQuery.isLoading}
                  onClick={() => toggleAuto.mutate(!autoPolicyQuery.data?.auto_approve)}
                >
                  {autoPolicyQuery.data?.auto_approve ? 'Disable' : 'Enable'}
                </Button>
              </div>
              <div className="text-xs text-muted-foreground">
                {autoPolicyQuery.data?.auto_approve
                  ? 'Auto-approve ON (< write.shared only)'
                  : 'Manual approval required'}
              </div>
            </section>

            <section className="space-y-2 rounded-md border border-border p-3">
              <h3 className="text-sm font-medium">{t(locale, 'principals.drawer.mcp')}</h3>
              {servers.length === 0 ? (
                <p className="text-xs text-muted-foreground">No MCP servers registered.</p>
              ) : (
                <div className="space-y-1.5">
                  {servers.map((srv) => {
                    const allowed = grantMap.has(srv.name) ? Boolean(grantMap.get(srv.name)) : true;
                    return (
                      <div key={srv.name} className="flex items-center justify-between text-xs border-t pt-1.5 first:border-t-0 first:pt-0">
                        <div>
                          <code className="font-mono">{srv.name}</code>{' '}
                          <span className="text-muted-foreground">({srv.transport})</span>
                        </div>
                        <Button
                          size="sm"
                          variant={allowed ? 'outline' : 'default'}
                          disabled={toggleMcp.isPending}
                          onClick={() => toggleMcp.mutate({ serverName: srv.name, allowed: !allowed })}
                        >
                          {allowed ? 'Deny' : 'Allow'}
                        </Button>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          </>
        ) : null}

        <section className="space-y-3 rounded-md border border-border p-3">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-medium">{t(locale, 'principals.drawer.tokens')}</h3>
            <Badge variant="outline">{tokensQuery.data?.storage ?? '—'}</Badge>
          </div>

          {issuedToken ? (
            <div className="rounded border border-amber-500/50 bg-amber-500/10 p-2.5 text-xs space-y-1.5">
              <div className="font-medium">{t(locale, 'principals.drawer.tokens_once')}</div>
              <pre className="break-all whitespace-pre-wrap font-mono text-xs bg-background p-2 rounded border">
                {issuedToken}
              </pre>
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(issuedToken);
                      emitToast('Token copied', 'success');
                    } catch {
                      emitToast('Copy manually from box', 'default');
                    }
                  }}
                >
                  Copy
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setIssuedToken(null)}>
                  Dismiss
                </Button>
              </div>
            </div>
          ) : null}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-xs">
            <label className="space-y-0.5">
              <span className="text-muted-foreground">Workspace</span>
              <Input value={ws} onChange={(e) => setWs(e.target.value)} className="h-8 font-mono text-xs" />
            </label>
            <label className="space-y-0.5">
              <span className="text-muted-foreground">Risk class</span>
              <select
                aria-label="Token risk class"
                value={riskClass}
                onChange={(e) => setRiskClass(e.target.value as RiskClass)}
                className="h-8 w-full rounded-md border border-border bg-background px-2 text-xs"
              >
                <option value="read">read</option>
                <option value="write.local">write.local</option>
                <option value="write.shared">write.shared</option>
                <option value="egress">egress</option>
                <option value="destructive">destructive</option>
              </select>
            </label>
            <label className="space-y-0.5 sm:col-span-2">
              <span className="text-muted-foreground">Scopes (comma-separated)</span>
              <Input
                value={scopesRaw}
                onChange={(e) => setScopesRaw(e.target.value)}
                className="h-8 font-mono text-xs"
              />
            </label>
            <label className="space-y-0.5">
              <span className="text-muted-foreground">TTL (hours, max 24)</span>
              <Input value={ttlHours} onChange={(e) => setTtlHours(e.target.value)} className="h-8 text-xs" />
            </label>
            <label className="space-y-0.5">
              <span className="text-muted-foreground">Max depth (1–3)</span>
              <Input value={maxDepth} onChange={(e) => setMaxDepth(e.target.value)} className="h-8 text-xs" />
            </label>
            <label className="space-y-0.5 sm:col-span-2">
              <span className="text-muted-foreground">Parent token ID (optional, attenuates)</span>
              <Input
                value={parentTokenId}
                onChange={(e) => setParentTokenId(e.target.value)}
                placeholder="cap_..."
                className="h-8 font-mono text-xs"
              />
            </label>
          </div>
          <Button size="sm" disabled={issue.isPending} onClick={() => issue.mutate()}>
            {t(locale, 'principals.action.issue_token')}
          </Button>

          <div className="space-y-1.5 pt-2 border-t">
            {tokens.length === 0 ? (
              <p className="text-xs text-muted-foreground">No capability tokens issued.</p>
            ) : (
              tokens.map((tk) => (
                <div key={tk.token_id} className="flex flex-wrap items-center justify-between gap-2 text-xs border rounded p-2">
                  <div className="space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <code className="font-mono">{tk.token_id}</code>
                      <Badge variant={tk.revoked ? 'destructive' : 'success'}>
                        {tk.revoked ? 'revoked' : 'active'}
                      </Badge>
                      <Badge variant="outline">{tk.risk_class}</Badge>
                      <span className="text-muted-foreground">
                        depth {tk.depth}/{tk.max_depth}
                      </span>
                    </div>
                    <div className="text-xs text-muted-foreground">
                      {tk.workspace_id} · scope: {tk.scope.join(', ') || '—'} · exp: {formatTs(tk.expires_at)}
                    </div>
                  </div>
                  {!tk.revoked ? (
                    <Button
                      size="sm"
                      variant="destructive"
                      disabled={revoke.isPending}
                      onClick={() => setRevokeTokenId(tk.token_id)}
                    >
                      {t(locale, 'principals.action.revoke')}
                    </Button>
                  ) : null}
                </div>
              ))
            )}
          </div>
        </section>

        <section className="space-y-2 rounded-md border border-border p-3">
          <h3 className="text-sm font-semibold">Roles &amp; Tags (F12)</h3>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <div>
              <label className="text-xs text-muted-foreground">Roles (comma-separated)</label>
              <Input
                aria-label="Principal roles"
                value={rolesInput}
                onChange={(e) => setRolesInput(e.target.value)}
                placeholder="data-engineer, ops"
                className="h-8 text-xs font-mono"
              />
            </div>
            <div>
              <label className="text-xs text-muted-foreground">Tags (comma-separated)</label>
              <Input
                aria-label="Principal tags"
                value={tagsInput}
                onChange={(e) => setTagsInput(e.target.value)}
                placeholder="etl, reporting"
                className="h-8 text-xs font-mono"
              />
            </div>
          </div>
          <div className="flex justify-end">
            <Button
              size="sm"
              variant="outline"
              disabled={saveRolesTags.isPending}
              onClick={() => saveRolesTags.mutate()}
            >
              {saveRolesTags.isPending ? 'Saving…' : 'Save roles & tags'}
            </Button>
          </div>
        </section>

        <PrincipalPermissionsPanel
          principalId={principal.id}
          principalKind={principal.kind}
          workspaces={principal.workspaces ?? []}
        />

        <ConfirmDialog
          open={revokeTokenId !== null}
          title="Revoke capability token?"
          description={`Confirm revoking token ${revokeTokenId ?? ''}.`}
          confirmLabel={t(locale, 'principals.action.revoke')}
          cancelLabel={t(locale, 'principals.action.cancel')}
          destructive
          onCancel={() => setRevokeTokenId(null)}
          onConfirm={() => {
            if (revokeTokenId) revoke.mutate(revokeTokenId);
          }}
        />
      </div>
    </div>
  );
}
