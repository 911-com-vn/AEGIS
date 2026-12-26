import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { installSkill, listSkillLibrary, publishSkill } from '~/api/ops_extras';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

export function SkillsLibraryPanel() {
  const qc = useQueryClient();
  const libQuery = useQuery({
    queryKey: ['skills', 'library'],
    queryFn: listSkillLibrary,
    staleTime: 15_000,
    retry: false,
  });

  const [skillId, setSkillId] = useState('');
  const [content, setContent] = useState('');
  const [sourceRepo, setSourceRepo] = useState('');
  const [commitSha, setCommitSha] = useState('');
  const [installAgentId, setInstallAgentId] = useState('');
  const [error, setError] = useState<string | null>(null);

  const publishMut = useMutation({
    mutationFn: () =>
      publishSkill({
        skill_id: skillId.trim(),
        content,
        ...(sourceRepo.trim() ? { source_repo: sourceRepo.trim() } : {}),
        ...(commitSha.trim() ? { commit_sha: commitSha.trim() } : {}),
      }),
    onSuccess: (res) => {
      setError(null);
      setSkillId('');
      setContent('');
      setSourceRepo('');
      setCommitSha('');
      void qc.invalidateQueries({ queryKey: ['skills', 'library'] });
      emitToast(`Published ${res.item.skill_id} rev #${res.item.revision}`, 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const installMut = useMutation({
    mutationFn: ({ id, revision }: { id: string; revision?: number }) =>
      installSkill(id, {
        agent_id: installAgentId.trim(),
        ...(revision ? { revision } : {}),
      }),
    onSuccess: (res) => {
      setError(null);
      void qc.invalidateQueries({ queryKey: ['skills', 'library'] });
      emitToast(`Installed ${res.install.skill_id} → ${res.install.agent_id}`, 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const items = libQuery.data?.items ?? [];
  const installs = libQuery.data?.installs ?? [];

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h3 className="text-[15px] font-semibold">
            Skills Library ({libQuery.data?.storage ?? '—'})
          </h3>
          <p className="text-xs text-muted-foreground">
            Publish immutable skill revisions and install them for agents (/api/v1/skills/library).
          </p>
        </div>
        <Button size="sm" variant="ghost" onClick={() => void libQuery.refetch()}>
          Refresh
        </Button>
      </div>

      <form
        className="space-y-2 rounded-md border border-border bg-muted/20 p-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (!skillId.trim()) {
            setError('skill_id is required');
            return;
          }
          publishMut.mutate();
        }}
      >
        <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
          <Input
            aria-label="Skill ID"
            placeholder="skill-slug"
            value={skillId}
            onChange={(e) => setSkillId(e.target.value)}
            className="h-8 text-xs font-mono"
          />
          <Input
            aria-label="Source repo (optional)"
            placeholder="owner/repo (optional)"
            value={sourceRepo}
            onChange={(e) => setSourceRepo(e.target.value)}
            className="h-8 text-xs font-mono"
          />
          <Input
            aria-label="Commit SHA (optional)"
            placeholder="40-char commit SHA"
            value={commitSha}
            onChange={(e) => setCommitSha(e.target.value)}
            className="h-8 text-xs font-mono"
          />
        </div>
        <textarea
          aria-label="Skill content"
          rows={3}
          placeholder="# SKILL.md content…"
          value={content}
          onChange={(e) => setContent(e.target.value)}
          className="w-full rounded-md border border-border bg-background p-2 text-xs font-mono"
        />
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="flex items-center gap-2">
            <Input
              aria-label="Install target agent ID"
              placeholder="agent ID for install (agt_…)"
              value={installAgentId}
              onChange={(e) => setInstallAgentId(e.target.value)}
              className="h-8 w-52 text-xs font-mono"
            />
          </div>
          <Button type="submit" size="sm" disabled={publishMut.isPending}>
            {publishMut.isPending ? 'Publishing…' : 'Publish skill'}
          </Button>
        </div>
      </form>

      {error ? (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      ) : null}

      {libQuery.isLoading ? (
        <p className="text-xs text-muted-foreground">Loading skills…</p>
      ) : items.length === 0 ? (
        <p className="text-xs text-muted-foreground">No skill revisions published yet.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-2 py-1.5">Skill</th>
                <th className="px-2 py-1.5">Rev</th>
                <th className="px-2 py-1.5">SHA-256</th>
                <th className="px-2 py-1.5 text-right">Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((rev) => (
                <tr key={`${rev.skill_id}-${rev.revision}`} className="border-t">
                  <td className="px-2 py-1.5 font-mono">{rev.skill_id}</td>
                  <td className="px-2 py-1.5">
                    <Badge variant="outline">v{rev.revision}</Badge>
                  </td>
                  <td className="px-2 py-1.5 font-mono text-muted-foreground">
                    {rev.sha256?.slice(0, 12) ?? '—'}
                  </td>
                  <td className="px-2 py-1.5 text-right">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={installMut.isPending || !installAgentId.trim()}
                      onClick={() => installMut.mutate({ id: rev.skill_id, revision: rev.revision })}
                    >
                      Install
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {installs.length > 0 ? (
        <div className="space-y-1 pt-1 border-t border-border">
          <p className="text-xs font-medium">Installed ({installs.length})</p>
          <div className="flex flex-wrap gap-1.5">
            {installs.map((inst, idx) => (
              <Badge key={`${inst.agent_id}-${inst.skill_id}-${idx}`} variant="secondary" className="font-mono text-[11px]">
                {inst.agent_id}: {inst.skill_id}@v{inst.revision}
              </Badge>
            ))}
          </div>
        </div>
      ) : null}
    </section>
  );
}
