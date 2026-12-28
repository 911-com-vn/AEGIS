import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  archiveWorkspaceTeam,
  createWorkspaceTeam,
  listTeamMembers,
  listWorkspaceMembers,
  listWorkspaceTeams,
  removeTeamMember,
  removeWorkspaceMember,
  upsertTeamMember,
  upsertWorkspaceMember,
} from '~/api/org';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip -> AEGIS Wave Org-1: Workspace Memberships (owner/admin/operator/viewer)
 * & Teams/Departments (workspace_open / team_private, lead / member).
 */
export function WorkspaceMembersTeamsPanel({ workspaceId }: { workspaceId: string }) {
  const qc = useQueryClient();

  const [memberId, setMemberId] = useState('');
  const [memberRole, setMemberRole] = useState<'owner' | 'admin' | 'operator' | 'viewer'>('operator');
  const [teamName, setTeamName] = useState('');
  const [teamVisibility, setTeamVisibility] = useState<'team_private' | 'workspace_open'>('team_private');
  const [selectedTeamId, setSelectedTeamId] = useState<string | null>(null);
  const [teamMemberId, setTeamMemberId] = useState('');
  const [teamMemberRole, setTeamMemberRole] = useState<'lead' | 'member'>('member');

  const membersQuery = useQuery({
    queryKey: ['ws-org-members', workspaceId],
    queryFn: () => listWorkspaceMembers(workspaceId),
    enabled: Boolean(workspaceId),
    retry: false,
  });

  const teamsQuery = useQuery({
    queryKey: ['ws-org-teams', workspaceId],
    queryFn: () => listWorkspaceTeams(workspaceId),
    enabled: Boolean(workspaceId),
    retry: false,
  });

  const teamMembersQuery = useQuery({
    queryKey: ['ws-org-team-members', workspaceId, selectedTeamId],
    queryFn: () => listTeamMembers(workspaceId, selectedTeamId!),
    enabled: Boolean(workspaceId && selectedTeamId),
    retry: false,
  });

  const addMemberMut = useMutation({
    mutationFn: () =>
      upsertWorkspaceMember(workspaceId, memberId.trim(), {
        role: memberRole,
        status: 'active',
      }),
    onSuccess: (res) => {
      setMemberId('');
      void qc.invalidateQueries({ queryKey: ['ws-org-members', workspaceId] });
      emitToast(`Đã cập nhật thành viên ${res.member.principal_id} (${res.member.role}).`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const removeMemberMut = useMutation({
    mutationFn: (pid: string) => removeWorkspaceMember(workspaceId, pid),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['ws-org-members', workspaceId] });
      emitToast('Đã gỡ thành viên khỏi workspace.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const createTeamMut = useMutation({
    mutationFn: () =>
      createWorkspaceTeam(workspaceId, {
        name: teamName.trim(),
        default_resource_visibility: teamVisibility,
      }),
    onSuccess: (res) => {
      setTeamName('');
      setSelectedTeamId(res.team.id);
      void qc.invalidateQueries({ queryKey: ['ws-org-teams', workspaceId] });
      emitToast(`Đã tạo phòng ban/team ${res.team.name}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const archiveTeamMut = useMutation({
    mutationFn: (teamId: string) => archiveWorkspaceTeam(workspaceId, teamId),
    onSuccess: () => {
      setSelectedTeamId(null);
      void qc.invalidateQueries({ queryKey: ['ws-org-teams', workspaceId] });
      emitToast('Đã lưu trữ team.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const addTeamMemberMut = useMutation({
    mutationFn: () =>
      upsertTeamMember(workspaceId, selectedTeamId!, {
        principal_id: teamMemberId.trim(),
        role: teamMemberRole,
      }),
    onSuccess: () => {
      setTeamMemberId('');
      void qc.invalidateQueries({ queryKey: ['ws-org-team-members', workspaceId, selectedTeamId] });
      emitToast('Đã thêm thành viên vào team.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const removeTeamMemberMut = useMutation({
    mutationFn: (pid: string) => removeTeamMember(workspaceId, selectedTeamId!, pid),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['ws-org-team-members', workspaceId, selectedTeamId] });
      emitToast('Đã xoá khỏi team.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const members = membersQuery.data?.members ?? [];
  const teams = teamsQuery.data?.teams ?? [];
  const teamMembers = teamMembersQuery.data?.members ?? [];

  return (
    <section
      className="space-y-4 rounded-md border border-border p-3 text-xs"
      data-testid="workspace-members-teams-panel"
    >
      {/* Workspace Memberships */}
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-medium">Thành viên Workspace ({members.length})</h3>
          <Badge variant="outline">Org-1</Badge>
        </div>
        <div className="flex gap-1.5">
          <Input
            aria-label="Member principal ID"
            className="h-8 text-xs"
            placeholder="usr_alice hoặc agt_coder"
            value={memberId}
            onChange={(e) => setMemberId(e.target.value)}
          />
          <select
            aria-label="Member role"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={memberRole}
            onChange={(e) =>
              setMemberRole(e.target.value as 'owner' | 'admin' | 'operator' | 'viewer')
            }
          >
            <option value="owner">owner</option>
            <option value="admin">admin</option>
            <option value="operator">operator</option>
            <option value="viewer">viewer</option>
          </select>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!memberId.trim() || addMemberMut.isPending}
            onClick={() => addMemberMut.mutate()}
          >
            Thêm
          </Button>
        </div>
        {members.length === 0 ? (
          <p className="text-muted-foreground">Chưa có thành viên nào trong danh sách phân quyền riêng.</p>
        ) : (
          <div className="space-y-1">
            {members.map((m) => (
              <div
                key={m.id}
                className="flex items-center justify-between gap-2 rounded border border-border px-2 py-1"
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <Badge variant="secondary">{m.principal_kind}</Badge>
                  <code className="font-mono truncate">{m.principal_id}</code>
                  <Badge variant={m.role === 'owner' ? 'default' : 'outline'}>{m.role}</Badge>
                </div>
                <button
                  type="button"
                  className="text-destructive hover:underline shrink-0"
                  onClick={() => removeMemberMut.mutate(m.principal_id)}
                >
                  Gỡ
                </button>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Teams / Departments */}
      <div className="border-t border-border pt-3 space-y-2">
        <h3 className="text-sm font-medium">Phòng ban / Teams ({teams.length})</h3>
        <div className="flex gap-1.5">
          <Input
            aria-label="New team name"
            className="h-8 text-xs"
            placeholder="Tên Team (VD: Platform Eng)"
            value={teamName}
            onChange={(e) => setTeamName(e.target.value)}
          />
          <select
            aria-label="Team visibility"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={teamVisibility}
            onChange={(e) =>
              setTeamVisibility(e.target.value as 'team_private' | 'workspace_open')
            }
          >
            <option value="team_private">team_private</option>
            <option value="workspace_open">workspace_open</option>
          </select>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!teamName.trim() || createTeamMut.isPending}
            onClick={() => createTeamMut.mutate()}
          >
            Tạo Team
          </Button>
        </div>

        {teams.length === 0 ? (
          <p className="text-muted-foreground">Chưa có Team nào.</p>
        ) : (
          <div className="space-y-1.5">
            {teams.map((tm) => (
              <div
                key={tm.id}
                className={`rounded border p-2 space-y-1.5 ${
                  selectedTeamId === tm.id ? 'border-primary bg-muted/30' : 'border-border'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <button
                    type="button"
                    className="text-left font-medium hover:underline"
                    onClick={() => setSelectedTeamId(selectedTeamId === tm.id ? null : tm.id)}
                  >
                    {tm.name}{' '}
                    <span className="font-mono text-muted-foreground">({tm.slug})</span>
                  </button>
                  <div className="flex items-center gap-1.5">
                    <Badge variant="outline">{tm.default_resource_visibility}</Badge>
                    <button
                      type="button"
                      className="text-destructive hover:underline"
                      onClick={() => archiveTeamMut.mutate(tm.id)}
                    >
                      Lưu trữ
                    </button>
                  </div>
                </div>

                {selectedTeamId === tm.id ? (
                  <div className="border-t border-border pt-2 space-y-1.5">
                    <div className="flex gap-1.5">
                      <Input
                        aria-label="Team member principal ID"
                        className="h-7 text-xs"
                        placeholder="usr_... hoặc agt_..."
                        value={teamMemberId}
                        onChange={(e) => setTeamMemberId(e.target.value)}
                      />
                      <select
                        aria-label="Team member role"
                        className="h-7 rounded border border-border bg-background px-1.5 text-xs"
                        value={teamMemberRole}
                        onChange={(e) => setTeamMemberRole(e.target.value as 'lead' | 'member')}
                      >
                        <option value="lead">lead</option>
                        <option value="member">member</option>
                      </select>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={!teamMemberId.trim() || addTeamMemberMut.isPending}
                        onClick={() => addTeamMemberMut.mutate()}
                      >
                        Gán
                      </Button>
                    </div>
                    {teamMembers.map((m) => (
                      <div key={m.id} className="flex items-center justify-between text-[11px]">
                        <span>
                          <code className="font-mono">{m.principal_id}</code> ({m.role})
                        </span>
                        <button
                          type="button"
                          className="text-destructive hover:underline"
                          onClick={() => removeTeamMemberMut.mutate(m.principal_id)}
                        >
                          Xoá
                        </button>
                      </div>
                    ))}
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
