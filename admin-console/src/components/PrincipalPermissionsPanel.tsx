import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  getAgentInteractionPolicy,
  getPermissionCatalog,
  listPrincipalGrants,
  patchAgentInteractionPolicy,
  revokePrincipalGrant,
  upsertPrincipalGrant,
} from '~/api/org';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

const HUMAN_ONLY_LOCK: Record<string, boolean> = {
  canReceiveAssignmentsFromAgents: false,
  canReceiveMentionsFromAgents: false,
  canReceiveCommentsFromAgents: false,
  canReceiveTaskEditsFromAgents: false,
  canReceiveConfigurationChangesFromAgents: false,
};

/**
 * Paperclip -> AEGIS Wave Org-2: Scoped Permission Grants & 11-control
 * Agent-to-Agent Interaction Guardrails inside PrincipalDetailDrawer.
 */
export function PrincipalPermissionsPanel({
  principalId,
  principalKind,
  workspaces,
}: {
  principalId: string;
  principalKind: 'human' | 'agent' | string;
  workspaces: string[];
}) {
  const qc = useQueryClient();
  const [wsId, setWsId] = useState(workspaces[0] || 'ws_default');
  const [selectedPerm, setSelectedPerm] = useState('factories:write');
  const [scopeFactoryIds, setScopeFactoryIds] = useState('');

  const catalogQuery = useQuery({
    queryKey: ['permission-catalog'],
    queryFn: getPermissionCatalog,
    staleTime: 60_000,
    retry: false,
  });

  const grantsQuery = useQuery({
    queryKey: ['principal-grants', wsId, principalId],
    queryFn: () => listPrincipalGrants(wsId, principalId),
    enabled: Boolean(wsId && principalId),
    retry: false,
  });

  const interactionQuery = useQuery({
    queryKey: ['agent-interactions', wsId, principalId],
    queryFn: () => getAgentInteractionPolicy(wsId, principalId),
    enabled: Boolean(wsId && principalId && principalKind === 'agent'),
    retry: false,
  });

  const grantMut = useMutation({
    mutationFn: () => {
      const fids = scopeFactoryIds
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      return upsertPrincipalGrant(wsId, principalId, {
        permission_key: selectedPerm,
        principal_kind: principalKind,
        scope: fids.length > 0 ? { factory_ids: fids } : {},
      });
    },
    onSuccess: (res) => {
      setScopeFactoryIds('');
      void qc.invalidateQueries({ queryKey: ['principal-grants', wsId, principalId] });
      emitToast(`Đã cấp quyền ${res.grant.permission_key}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const revokeMut = useMutation({
    mutationFn: (permKey: string) => revokePrincipalGrant(wsId, principalId, permKey),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['principal-grants', wsId, principalId] });
      emitToast('Đã thu hồi quyền.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const patchInteractionMut = useMutation({
    mutationFn: (overrides: Record<string, boolean | null>) =>
      patchAgentInteractionPolicy(wsId, principalId, overrides),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['agent-interactions', wsId, principalId] });
      emitToast('Đã cập nhật chính sách tương tác Agent.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const catalog = catalogQuery.data?.permissions ?? [];
  const interactionKeys = catalogQuery.data?.interaction_keys ?? [];
  const grants = grantsQuery.data?.grants ?? [];
  const effectiveInteractions = interactionQuery.data?.policy?.effective ?? {};

  return (
    <section
      className="space-y-4 rounded-md border border-border p-3 text-xs"
      data-testid="principal-permissions-panel"
    >
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <h3 className="text-sm font-medium">Phân quyền chi tiết (Org-2 Scoped RBAC)</h3>
        <Input
          aria-label="Permission workspace ID"
          className="h-7 w-40 text-xs font-mono"
          value={wsId}
          onChange={(e) => setWsId(e.target.value)}
        />
      </div>

      {/* Scoped Permission Grants */}
      <div className="space-y-2">
        <div className="flex flex-wrap gap-1.5">
          <select
            aria-label="Select permission key"
            className="h-8 flex-1 rounded-md border border-border bg-background px-2 text-xs font-mono"
            value={selectedPerm}
            onChange={(e) => setSelectedPerm(e.target.value)}
          >
            {catalog.length > 0 ? (
              catalog.map((p) => (
                <option key={p.key} value={p.key}>
                  {p.key} ({p.group})
                </option>
              ))
            ) : (
              <option value="factories:write">factories:write</option>
            )}
          </select>
          <Input
            aria-label="Scope factory IDs"
            className="h-8 w-44 text-xs"
            placeholder="Scope factory_ids (tùy chọn)"
            value={scopeFactoryIds}
            onChange={(e) => setScopeFactoryIds(e.target.value)}
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={grantMut.isPending}
            onClick={() => grantMut.mutate()}
          >
            Cấp quyền
          </Button>
        </div>

        {grants.length === 0 ? (
          <p className="text-muted-foreground">Chưa có quyền cấp riêng (explicit grant) nào.</p>
        ) : (
          <div className="space-y-1">
            {grants.map((g) => (
              <div
                key={g.id}
                className="flex items-center justify-between gap-2 rounded border border-border px-2 py-1"
              >
                <div className="flex items-center gap-1.5 flex-wrap">
                  <Badge variant="secondary" className="font-mono">
                    {g.permission_key}
                  </Badge>
                  {g.scope && Object.keys(g.scope).length > 0 ? (
                    <code className="text-[10px] text-muted-foreground">
                      {JSON.stringify(g.scope)}
                    </code>
                  ) : (
                    <span className="text-[10px] text-muted-foreground">toàn workspace</span>
                  )}
                </div>
                <button
                  type="button"
                  className="text-destructive hover:underline"
                  onClick={() => revokeMut.mutate(g.permission_key)}
                >
                  Thu hồi
                </button>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* 11 Agent-to-Agent Interaction Guardrails */}
      {principalKind === 'agent' ? (
        <div className="border-t border-border pt-3 space-y-2" data-testid="agent-interaction-controls">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="font-medium">Kiểm soát Tương tác Agent ↔ Agent (11 công tắc)</div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={patchInteractionMut.isPending}
              onClick={() => patchInteractionMut.mutate(HUMAN_ONLY_LOCK)}
            >
              Khoá chỉ nhận từ Human
            </Button>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
            {interactionKeys.map((k) => {
              const enabled = effectiveInteractions[k] !== false;
              return (
                <label
                  key={k}
                  className="flex items-center justify-between gap-2 rounded border border-border px-2 py-1 cursor-pointer"
                >
                  <span className="font-mono text-[11px] truncate" title={k}>
                    {k}
                  </span>
                  <input
                    type="checkbox"
                    checked={enabled}
                    onChange={(e) =>
                      patchInteractionMut.mutate({ [k]: e.target.checked })
                    }
                  />
                </label>
              );
            })}
          </div>
        </div>
      ) : null}
    </section>
  );
}
