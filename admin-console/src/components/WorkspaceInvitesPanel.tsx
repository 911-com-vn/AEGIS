import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createWorkspaceInvite,
  listJoinRequests,
  listWorkspaceInvites,
  reviewJoinRequest,
  revokeWorkspaceInvite,
} from '~/api/org';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip -> AEGIS Wave Org-3: One-time SHA-256 Invite Links & Join Requests
 * Approval Panel inside WorkspaceDetailDrawer.
 */
export function WorkspaceInvitesPanel({ workspaceId }: { workspaceId: string }) {
  const qc = useQueryClient();
  const [joinType, setJoinType] = useState<'human' | 'agent' | 'both'>('both');
  const [defaultRole, setDefaultRole] = useState<'owner' | 'admin' | 'operator' | 'viewer'>('operator');
  const [lastToken, setLastToken] = useState<string | null>(null);
  const [lastClaimSecret, setLastClaimSecret] = useState<string | null>(null);

  const invitesQuery = useQuery({
    queryKey: ['ws-invites', workspaceId],
    queryFn: () => listWorkspaceInvites(workspaceId),
    enabled: Boolean(workspaceId),
    retry: false,
  });

  const joinReqsQuery = useQuery({
    queryKey: ['ws-join-requests', workspaceId],
    queryFn: () => listJoinRequests(workspaceId),
    enabled: Boolean(workspaceId),
    retry: false,
  });

  const createInvMut = useMutation({
    mutationFn: () =>
      createWorkspaceInvite(workspaceId, {
        allowed_join_types: joinType,
        default_role: defaultRole,
        expires_in_hours: 72,
      }),
    onSuccess: (res) => {
      setLastToken(res.token);
      void qc.invalidateQueries({ queryKey: ['ws-invites', workspaceId] });
      emitToast('Đã tạo link mời 1 lần (chỉ hiển thị token lần này).', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const revokeInvMut = useMutation({
    mutationFn: (id: string) => revokeWorkspaceInvite(workspaceId, id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['ws-invites', workspaceId] });
      emitToast('Đã thu hồi lời mời.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const reviewMut = useMutation({
    mutationFn: ({ id, approve }: { id: string; approve: boolean }) =>
      reviewJoinRequest(workspaceId, id, approve),
    onSuccess: (res, vars) => {
      if (res.claim_secret) setLastClaimSecret(res.claim_secret);
      void qc.invalidateQueries({ queryKey: ['ws-join-requests', workspaceId] });
      void qc.invalidateQueries({ queryKey: ['operator-inbox'] });
      emitToast(vars.approve ? 'Đã phê duyệt yêu cầu gia nhập.' : 'Đã từ chối yêu cầu.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const invites = invitesQuery.data?.invites ?? [];
  const joinReqs = joinReqsQuery.data?.join_requests ?? [];

  return (
    <section
      className="space-y-4 rounded-md border border-border p-3 text-xs"
      data-testid="workspace-invites-panel"
    >
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-medium">Mời thành viên & Agent ({invites.length})</h3>
          <Badge variant="outline">Org-3</Badge>
        </div>
        <div className="flex flex-wrap gap-1.5">
          <select
            aria-label="Invite join type"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={joinType}
            onChange={(e) => setJoinType(e.target.value as 'human' | 'agent' | 'both')}
          >
            <option value="both">human + agent</option>
            <option value="human">human</option>
            <option value="agent">agent</option>
          </select>
          <select
            aria-label="Invite default role"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={defaultRole}
            onChange={(e) =>
              setDefaultRole(e.target.value as 'owner' | 'admin' | 'operator' | 'viewer')
            }
          >
            <option value="operator">operator</option>
            <option value="viewer">viewer</option>
            <option value="admin">admin</option>
            <option value="owner">owner</option>
          </select>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={createInvMut.isPending}
            onClick={() => createInvMut.mutate()}
          >
            Tạo link mời
          </Button>
        </div>

        {lastToken ? (
          <div
            className="rounded border border-amber-500/40 bg-amber-500/10 p-2 space-y-1"
            data-testid="invite-token-once"
          >
            <div className="font-medium">Token mời (chỉ hiện 1 lần — lưu SHA-256 hash trên server):</div>
            <code className="block font-mono break-all text-[11px]">{lastToken}</code>
          </div>
        ) : null}

        {invites.slice(0, 5).map((inv) => {
          const state = inv.revoked_at ? 'revoked' : inv.accepted_at ? 'accepted' : 'active';
          return (
            <div
              key={inv.id}
              className="flex items-center justify-between gap-2 rounded border border-border px-2 py-1"
            >
              <div className="flex items-center gap-1.5 flex-wrap">
                <code className="font-mono">{inv.id}</code>
                <Badge variant="secondary">{inv.allowed_join_types}</Badge>
                <Badge variant="outline">{inv.default_role}</Badge>
                <Badge variant={state === 'active' ? 'success' : 'secondary'}>{state}</Badge>
              </div>
              {state === 'active' ? (
                <button
                  type="button"
                  className="text-destructive hover:underline"
                  onClick={() => revokeInvMut.mutate(inv.id)}
                >
                  Thu hồi
                </button>
              ) : null}
            </div>
          );
        })}
      </div>

      {/* Join Requests */}
      <div className="border-t border-border pt-3 space-y-2">
        <h3 className="text-sm font-medium">Yêu cầu gia nhập ({joinReqs.length})</h3>
        {lastClaimSecret ? (
          <div className="rounded border border-emerald-500/40 bg-emerald-500/10 p-2 space-y-1">
            <div className="font-medium">Agent Claim Secret (1 lần):</div>
            <code className="block font-mono break-all text-[11px]">{lastClaimSecret}</code>
          </div>
        ) : null}
        {joinReqs.length === 0 ? (
          <p className="text-muted-foreground">Không có yêu cầu gia nhập nào.</p>
        ) : (
          <div className="space-y-1.5">
            {joinReqs.map((jr) => (
              <div
                key={jr.id}
                className="flex items-center justify-between gap-2 rounded border border-border px-2 py-1.5"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <Badge variant="secondary">{jr.request_type}</Badge>
                    <span className="font-mono truncate">
                      {jr.agent_name || jr.email_snapshot || jr.principal_id || jr.id}
                    </span>
                    <Badge
                      variant={
                        jr.status === 'approved'
                          ? 'success'
                          : jr.status === 'rejected'
                            ? 'destructive'
                            : 'warning'
                      }
                    >
                      {jr.status}
                    </Badge>
                  </div>
                </div>
                {jr.status === 'pending_approval' ? (
                  <div className="flex items-center gap-1.5 shrink-0">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={reviewMut.isPending}
                      onClick={() => reviewMut.mutate({ id: jr.id, approve: true })}
                    >
                      Duyệt
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={reviewMut.isPending}
                      onClick={() => reviewMut.mutate({ id: jr.id, approve: false })}
                    >
                      Từ chối
                    </Button>
                  </div>
                ) : null}
              </div>
            ))}
          </div>
        )}
      </div>
    </section>
  );
}
